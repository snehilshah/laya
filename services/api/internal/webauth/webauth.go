// Package webauth performs a dedicated OAuth 2.0 PKCE login for the
// Spotify Web API using the user's own Spotify Developer App.
//
// Why a second OAuth?
//
// go-librespot's session already produces a Bearer token, but that
// token is shared across every librespot user worldwide (it derives
// from librespot's hard-coded client ID). Spotify rate-limits Web API
// traffic on that token aggressively — `/v1/search` and large
// pagination loops 429 almost immediately.
//
// ncspot (Rust) works around this with two parallel OAuth flows: one
// using librespot's client ID for the streaming session, and one
// using ncspot's *own* Spotify Developer App client ID for the Web
// API. We do the same here — except we don't ship a client ID, the
// user provides their own. That way the quota belongs entirely to
// them.
package webauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// Scopes requested for the Web API token. These mirror what laya
// actually uses: read playlists, liked songs, followed artists.
var Scopes = []string{
	"user-read-email",
	"user-read-private",
	"user-library-read",
	"user-follow-read",
	"playlist-read-private",
	"playlist-read-collaborative",
}

const (
	authURL  = "https://accounts.spotify.com/authorize"
	tokenURL = "https://accounts.spotify.com/api/token"
)

type Options struct {
	ClientID  string
	CachePath string
}

// DefaultCachePath returns the default path for the cached Web API
// token (`~/.config/laya/webapi_token.json` on Linux).
func DefaultCachePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config dir: %w", err)
	}
	return filepath.Join(dir, appdir.Name, "webapi_token.json"), nil
}

type Client struct {
	cfg     oauth2.Config
	cache   string
	verify  string
	mu      sync.Mutex
	current *oauth2.Token
}

func New(opts Options) (*Client, error) {
	if opts.ClientID == "" {
		return nil, errors.New("Spotify Developer client ID is required " +
			"(see https://developer.spotify.com/dashboard) — pass -client-id or set LAYA_CLIENT_ID")
	}
	return &Client{
		cfg: oauth2.Config{
			ClientID: opts.ClientID,
			Scopes:   Scopes,
			Endpoint: oauth2.Endpoint{
				AuthURL:  authURL,
				TokenURL: tokenURL,
			},
		},
		cache: opts.CachePath,
	}, nil
}

// Token returns a valid access token, refreshing or re-authorizing as needed.
func (c *Client) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.current == nil {
		t, err := c.loadCache()
		if err != nil {
			return "", err
		}
		c.current = t
	}

	if c.current != nil && c.current.Valid() {
		return c.current.AccessToken, nil
	}

	if c.current != nil && c.current.RefreshToken != "" {
		ts := c.cfg.TokenSource(ctx, c.current)
		nt, err := ts.Token()
		if err == nil {
			c.current = nt
			_ = c.saveCache(nt)
			return nt.AccessToken, nil
		}
		// Refresh failed (e.g. revoked); fall through to fresh login.
	}

	t, err := c.interactiveLogin(ctx)
	if err != nil {
		return "", err
	}
	c.current = t
	_ = c.saveCache(t)
	return t.AccessToken, nil
}

// Wipe deletes the cached token. Used by `laya-spotify -logout`.
func (c *Client) Wipe() error {
	err := os.Remove(c.cache)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (c *Client) interactiveLogin(ctx context.Context) (*oauth2.Token, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("open callback port: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	c.cfg.RedirectURL = redirect

	verifier := oauth2.GenerateVerifier()
	state := randomState()
	url := c.cfg.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.S256ChallengeOption(verifier),
	)

	fmt.Println()
	fmt.Println(">> Open this URL in your browser to authorize Web API access:")
	fmt.Println()
	fmt.Println("   " + url)
	fmt.Println()
	fmt.Println("   (Make sure your Spotify Developer App has this redirect URI registered:")
	fmt.Printf("    %s )\n", redirect)
	fmt.Println()
	tryOpenBrowser(url)

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if e := q.Get("error"); e != "" {
				errCh <- fmt.Errorf("oauth: %s", e)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("login failed: " + e))
				return
			}
			if q.Get("state") != state {
				errCh <- errors.New("oauth: state mismatch")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("state mismatch"))
				return
			}
			code := q.Get("code")
			if code == "" {
				errCh <- errors.New("oauth: no code in callback")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><body><h2>laya: login successful.</h2>" +
				"<p>You can close this tab.</p></body></html>"))
			codeCh <- code
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = srv.Serve(listener) }()
	defer srv.Shutdown(context.Background())

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-errCh:
		return nil, err
	case code := <-codeCh:
		return c.cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	case <-time.After(5 * time.Minute):
		return nil, errors.New("oauth: timed out waiting for browser callback")
	}
}

func (c *Client) loadCache() (*oauth2.Token, error) {
	b, err := os.ReadFile(c.cache)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var t oauth2.Token
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (c *Client) saveCache(t *oauth2.Token) error {
	if err := os.MkdirAll(filepath.Dir(c.cache), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.cache, b, 0o600)
}

func randomState() string {
	return fmt.Sprintf("laya-%d", time.Now().UnixNano())
}

func tryOpenBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return
	}
	_ = cmd.Start()
}
