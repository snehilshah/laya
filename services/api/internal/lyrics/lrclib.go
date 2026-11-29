package lyrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	librespot "github.com/devgianlu/go-librespot"
)

// LRCLIBProvider hits https://lrclib.net/api/get. Free, no auth.
// Their TOS asks for a descriptive User-Agent — set LayaUA on init.
type LRCLIBProvider struct {
	HTTP *http.Client
	UA   string
	Log  librespot.Logger
}

// NewLRCLIB returns a provider with sane defaults.
func NewLRCLIB(log librespot.Logger) *LRCLIBProvider {
	return &LRCLIBProvider{
		HTTP: &http.Client{Timeout: 15 * time.Second},
		UA:   "Laya/0.x (https://github.com/snehilshah/laya)",
		Log:  log,
	}
}

func (p *LRCLIBProvider) Get(ctx context.Context, q Query) (*Lyrics, error) {
	if q.Title == "" || q.Artist == "" {
		return nil, ErrNotFound
	}
	v := url.Values{
		"track_name":  {q.Title},
		"artist_name": {q.Artist},
	}
	if q.Album != "" {
		v.Set("album_name", q.Album)
	}
	if q.DurationSec > 0 {
		v.Set("duration", strconv.Itoa(q.DurationSec))
	}
	u := "https://lrclib.net/api/get?" + v.Encode()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", p.UA)
	req.Header.Set("Accept", "application/json")
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, ErrNotFound
	}
	if resp.StatusCode == 429 {
		// LRCLIB doesn't usually 429 individuals, but honor it.
		return nil, ErrRateLimited
	}
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("lrclib status %d: %s", resp.StatusCode, string(body))
	}
	var r lrclibResp
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	if r.Instrumental {
		// Mark instrumental as a single tagged line so the .lrc still
		// communicates "no vocals" rather than appearing missing.
		return &Lyrics{Synced: false, Lines: []Line{{Words: "[Instrumental]"}}}, nil
	}
	if r.SyncedLyrics != "" {
		return parseSyncedLRC(r.SyncedLyrics), nil
	}
	if r.PlainLyrics != "" {
		return parsePlain(r.PlainLyrics), nil
	}
	return nil, ErrNotFound
}

type lrclibResp struct {
	ID           int     `json:"id"`
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	AlbumName    string  `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  string  `json:"plainLyrics"`
	SyncedLyrics string  `json:"syncedLyrics"`
}

var lrcStampRe = regexp.MustCompile(`^\[(\d{1,2}):(\d{2})(?:\.(\d{1,3}))?\](.*)$`)

func parseSyncedLRC(s string) *Lyrics {
	out := &Lyrics{Synced: true}
	for _, raw := range splitLines(s) {
		m := lrcStampRe.FindStringSubmatch(raw)
		if m == nil {
			// Plain line inside synced payload — keep with no stamp.
			if raw != "" {
				out.Lines = append(out.Lines, Line{Words: raw})
			}
			continue
		}
		mins, _ := strconv.Atoi(m[1])
		secs, _ := strconv.Atoi(m[2])
		ms := mins*60_000 + secs*1_000
		if m[3] != "" {
			frac, _ := strconv.Atoi(m[3])
			// LRC fractional: 2 digits = centiseconds, 3 digits = milliseconds.
			switch len(m[3]) {
			case 1:
				ms += frac * 100
			case 2:
				ms += frac * 10
			default:
				ms += frac
			}
		}
		out.Lines = append(out.Lines, Line{
			StartTimeMs: strconv.Itoa(ms),
			Words:       m[4],
		})
	}
	if len(out.Lines) == 0 {
		return nil
	}
	return out
}

func parsePlain(s string) *Lyrics {
	out := &Lyrics{Synced: false}
	for _, l := range splitLines(s) {
		out.Lines = append(out.Lines, Line{Words: l})
	}
	if len(out.Lines) == 0 {
		return nil
	}
	return out
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			line := s[start:i]
			if n := len(line); n > 0 && line[n-1] == '\r' {
				line = line[:n-1]
			}
			lines = append(lines, line)
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}
