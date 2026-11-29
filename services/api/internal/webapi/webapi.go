// Package webapi wraps the Spotify Web API.
//
// Endpoints under `api.spotify.com/v1/*` use a dedicated OAuth token
// from the user's own Spotify Developer App, giving them a private
// per-app rate-limit quota. The librespot session is kept around for
// internal endpoints (e.g. the lyrics fetch in internal/lyrics).
package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	librespot "github.com/devgianlu/go-librespot"
	"github.com/devgianlu/go-librespot/session"
)

const apiBase = "https://api.spotify.com"

// TokenSource yields a bearer token for api.spotify.com. Two impls:
// webauth.Client (per-user dev-app PKCE flow) and SessionTokenSource
// below (fallback to librespot session token — globally rate-limited).
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type Client struct {
	sess *session.Session
	auth TokenSource
	http *http.Client
	log  librespot.Logger
}

func New(sess *session.Session, auth TokenSource, log librespot.Logger) *Client {
	if log == nil {
		log = &librespot.NullLogger{}
	}
	if auth == nil {
		auth = NewSessionTokenSource(sess)
	}
	return &Client{
		sess: sess,
		auth: auth,
		http: &http.Client{Timeout: 30 * time.Second},
		log:  log,
	}
}

// NewSessionTokenSource wraps a librespot session as a TokenSource.
// Use this when the user has not provided their own Spotify Developer
// client_id. The token is shared with every other librespot user
// worldwide and will hit Spotify's global rate limits more easily.
func NewSessionTokenSource(sess *session.Session) TokenSource {
	return &sessionTokenSource{sess: sess}
}

type sessionTokenSource struct {
	sess *session.Session
}

func (s *sessionTokenSource) Token(ctx context.Context) (string, error) {
	return s.sess.Spclient().GetAccessToken(ctx, false)
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	const maxAttempts = 5
	var attempt int
	for {
		attempt++

		token, err := c.auth.Token(ctx)
		if err != nil {
			return fmt.Errorf("dev token: %w", err)
		}

		u := apiBase + path
		if q != nil {
			u += "?" + q.Encode()
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")

		resp, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("webapi %s: %w", path, err)
		}

		if resp.StatusCode == 429 {
			wait := parseRetryAfter(resp.Header.Get("Retry-After"))
			resp.Body.Close()
			if attempt >= maxAttempts {
				return fmt.Errorf("webapi %s: rate limited, giving up after %d attempts (last Retry-After=%s) — "+
					"check your Spotify Developer App quota at https://developer.spotify.com/dashboard",
					path, attempt, wait)
			}
			c.log.Warnf("Spotify rate-limited %s (Retry-After=%s); waiting before retry %d/%d",
				path, wait, attempt, maxAttempts)
			if err := sleepCtx(ctx, wait); err != nil {
				return err
			}
			continue
		}

		if resp.StatusCode == 401 {
			// Token expired between Token() and Do(); force-refresh next loop.
			resp.Body.Close()
			if attempt >= maxAttempts {
				return errors.New("webapi: 401 after retries; token may be revoked, try -logout")
			}
			continue
		}

		if resp.StatusCode/100 != 2 {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return fmt.Errorf("webapi %s status %d: %s", path, resp.StatusCode, string(body))
		}

		err = json.NewDecoder(resp.Body).Decode(out)
		resp.Body.Close()
		return err
	}
}

func parseRetryAfter(h string) time.Duration {
	if h == "" {
		return 10 * time.Second
	}
	if s, err := strconv.Atoi(h); err == nil {
		// Spotify returns whole seconds. Cap absurd values.
		if s < 1 {
			s = 1
		}
		if s > 60 {
			s = 60
		}
		return time.Duration(s) * time.Second
	}
	return 10 * time.Second
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type Artist struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Href string `json:"href"`
}

type Image struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type Album struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	ReleaseDate string   `json:"release_date"`
	Images      []Image  `json:"images"`
	Artists     []Artist `json:"artists"`
	TotalTracks int      `json:"total_tracks"`
}

type Track struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	DurationMs  int      `json:"duration_ms"`
	TrackNumber int      `json:"track_number"`
	DiscNumber  int      `json:"disc_number"`
	Explicit    bool     `json:"explicit"`
	IsPlayable  bool     `json:"is_playable"`
	Type        string   `json:"type"`
	Artists     []Artist `json:"artists"`
	Album       Album    `json:"album"`
}

type Me struct {
	ID      string `json:"id"`
	Country string `json:"country"`
	Product string `json:"product"` // "premium" | "free"
}

// Me fetches the current user profile. Needed for country code
// (region-restricted media) and to decide whether premium-only
// formats like 320 kbps Vorbis / FLAC will be honored.
func (c *Client) Me(ctx context.Context) (*Me, error) {
	var m Me
	if err := c.get(ctx, "/v1/me", nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (c *Client) Track(ctx context.Context, id string) (*Track, error) {
	var t Track
	if err := c.get(ctx, "/v1/tracks/"+id, url.Values{"market": {"from_token"}}, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

type ArtistDetail struct {
	Artist
	Genres []string `json:"genres"`
}

func (c *Client) Artist(ctx context.Context, id string) (*ArtistDetail, error) {
	var a ArtistDetail
	if err := c.get(ctx, "/v1/artists/"+id, nil, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

type albumTracksPage struct {
	Items []Track `json:"items"`
	Next  string  `json:"next"`
}

func (c *Client) AlbumWithTracks(ctx context.Context, id string) (*Album, []Track, error) {
	var alb Album
	if err := c.get(ctx, "/v1/albums/"+id, nil, &alb); err != nil {
		return nil, nil, err
	}
	tracks, err := c.paginate(ctx, "/v1/albums/"+id+"/tracks")
	if err != nil {
		return nil, nil, err
	}
	// Tracks fetched from /albums/{id}/tracks lack a nested album.
	// Fill it so the caller has full metadata.
	for i := range tracks {
		tracks[i].Album = alb
	}
	return &alb, tracks, nil
}

type playlistInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner struct {
		DisplayName string `json:"display_name"`
	} `json:"owner"`
}

type playlistItem struct {
	Track Track `json:"track"`
}

type playlistTracksPage struct {
	Items []playlistItem `json:"items"`
	Next  string         `json:"next"`
}

type Playlist struct {
	ID    string
	Name  string
	Owner string
}

func (c *Client) Playlist(ctx context.Context, id string) (*Playlist, []Track, error) {
	var info playlistInfo
	if err := c.get(ctx, "/v1/playlists/"+id, url.Values{"fields": {"id,name,owner.display_name"}}, &info); err != nil {
		return nil, nil, err
	}
	tracks, err := c.paginatePlaylist(ctx, "/v1/playlists/"+id+"/tracks")
	if err != nil {
		return nil, nil, err
	}
	return &Playlist{ID: info.ID, Name: info.Name, Owner: info.Owner.DisplayName}, tracks, nil
}

type savedItem struct {
	Track Track `json:"track"`
}

type savedPage struct {
	Items []savedItem `json:"items"`
	Next  string      `json:"next"`
}

func (c *Client) Liked(ctx context.Context) ([]Track, error) {
	var out []Track
	offset := 0
	for {
		var page savedPage
		err := c.get(ctx, "/v1/me/tracks", url.Values{
			"limit":  {"50"},
			"offset": {strconv.Itoa(offset)},
			"market": {"from_token"},
		}, &page)
		if err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			out = append(out, it.Track)
		}
		if page.Next == "" || len(page.Items) < 50 {
			return out, nil
		}
		offset += 50
	}
}

type followedPage struct {
	Artists struct {
		Items []Artist `json:"items"`
		Next  string   `json:"next"`
	} `json:"artists"`
}

func (c *Client) Followed(ctx context.Context) ([]Artist, error) {
	var out []Artist
	var after string
	for {
		q := url.Values{"type": {"artist"}, "limit": {"50"}}
		if after != "" {
			q.Set("after", after)
		}
		var page followedPage
		if err := c.get(ctx, "/v1/me/following", q, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Artists.Items...)
		if page.Artists.Next == "" || len(page.Artists.Items) == 0 {
			return out, nil
		}
		after = page.Artists.Items[len(page.Artists.Items)-1].ID
	}
}

type artistAlbumsPage struct {
	Items []Album `json:"items"`
	Next  string  `json:"next"`
}

func (c *Client) ArtistAlbums(ctx context.Context, artistID string) ([]Album, error) {
	var out []Album
	offset := 0
	for {
		var page artistAlbumsPage
		err := c.get(ctx, "/v1/artists/"+artistID+"/albums", url.Values{
			"include_groups": {"album,single"},
			"limit":          {"50"},
			"offset":         {strconv.Itoa(offset)},
			"market":         {"from_token"},
		}, &page)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.Next == "" || len(page.Items) < 50 {
			return out, nil
		}
		offset += 50
	}
}

type SearchResult struct {
	Tracks struct {
		Items []Track `json:"items"`
	} `json:"tracks"`
	Albums struct {
		Items []Album `json:"items"`
	} `json:"albums"`
	Artists struct {
		Items []Artist `json:"items"`
	} `json:"artists"`
	Playlists struct {
		Items []playlistInfo `json:"items"`
	} `json:"playlists"`
}

func (c *Client) Search(ctx context.Context, q string, types string, limit int) (*SearchResult, error) {
	var r SearchResult
	err := c.get(ctx, "/v1/search", url.Values{
		"q":     {q},
		"type":  {types},
		"limit": {strconv.Itoa(limit)},
	}, &r)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *Client) paginate(ctx context.Context, path string) ([]Track, error) {
	var out []Track
	offset := 0
	for {
		var page albumTracksPage
		if err := c.get(ctx, path, url.Values{
			"limit":  {"50"},
			"offset": {strconv.Itoa(offset)},
		}, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.Next == "" || len(page.Items) < 50 {
			return out, nil
		}
		offset += 50
	}
}

func (c *Client) paginatePlaylist(ctx context.Context, path string) ([]Track, error) {
	var out []Track
	offset := 0
	for {
		var page playlistTracksPage
		if err := c.get(ctx, path, url.Values{
			"limit":  {"100"},
			"offset": {strconv.Itoa(offset)},
			"market": {"from_token"},
		}, &page); err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			if it.Track.ID != "" {
				out = append(out, it.Track)
			}
		}
		if page.Next == "" || len(page.Items) < 100 {
			return out, nil
		}
		offset += 100
	}
}
