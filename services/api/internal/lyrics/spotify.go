package lyrics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	librespot "github.com/devgianlu/go-librespot"
	"github.com/devgianlu/go-librespot/session"
)

// SpotifyProvider hits spclient.wg.spotify.com/color-lyrics. Internal
// endpoint, librespot session token only. Retries on 429 once with
// Retry-After backoff (cap 30s) before giving up — the Chain falls
// through to LRCLIB at that point.
type SpotifyProvider struct {
	Sess *session.Session
	Log  librespot.Logger
}

func (p *SpotifyProvider) Get(ctx context.Context, q Query) (*Lyrics, error) {
	if q.SpotifyTrackID == "" {
		return nil, ErrNotFound
	}
	const maxAttempts = 2
	for attempt := 1; ; attempt++ {
		resp, err := p.Sess.Spclient().Request(ctx, "GET",
			"/color-lyrics/v2/track/"+q.SpotifyTrackID,
			url.Values{"format": {"json"}, "vocalRemoval": {"false"}, "market": {"from_token"}},
			spotifyLyricsHeaders(), nil)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.StatusCode == 404:
			resp.Body.Close()
			return nil, ErrNotFound
		case resp.StatusCode == 429:
			wait := parseRetryAfter(resp.Header.Get("Retry-After"))
			resp.Body.Close()
			if attempt >= maxAttempts {
				if p.Log != nil {
					p.Log.Warnf("spotify lyrics rate-limited (giving up after %d attempts) — falling back", attempt)
				}
				return nil, ErrRateLimited
			}
			if p.Log != nil {
				p.Log.Warnf("spotify lyrics rate-limited; waiting %s", wait)
			}
			if err := sleepCtx(ctx, wait); err != nil {
				return nil, err
			}
			continue
		case resp.StatusCode/100 != 2:
			resp.Body.Close()
			return nil, fmt.Errorf("spotify lyrics status %d", resp.StatusCode)
		}
		var lr spotifyLyricsResp
		err = json.NewDecoder(resp.Body).Decode(&lr)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		out := &Lyrics{Synced: lr.Lyrics.SyncType == "LINE_SYNCED"}
		for _, l := range lr.Lyrics.Lines {
			out.Lines = append(out.Lines, Line{StartTimeMs: l.StartTimeMs, Words: l.Words})
		}
		if len(out.Lines) == 0 {
			return nil, ErrNotFound
		}
		return out, nil
	}
}

type spotifyLyricsResp struct {
	Lyrics struct {
		SyncType string `json:"syncType"`
		Lines    []struct {
			StartTimeMs string `json:"startTimeMs"`
			Words       string `json:"words"`
		} `json:"lines"`
	} `json:"lyrics"`
}

func spotifyLyricsHeaders() http.Header {
	return http.Header{
		"Accept":          []string{"application/json"},
		"Accept-Language": []string{"en"},
		"app-platform":    []string{"WebPlayer"},
		"User-Agent": []string{
			"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 " +
				"(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36",
		},
	}
}

func parseRetryAfter(h string) time.Duration {
	if h == "" {
		return 5 * time.Second
	}
	if s, err := strconv.Atoi(h); err == nil {
		if s < 1 {
			s = 1
		}
		if s > 30 {
			s = 30
		}
		return time.Duration(s) * time.Second
	}
	return 5 * time.Second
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
