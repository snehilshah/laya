// Package lyrics owns the lyrics fetch + cache pipeline.
//
// Order: Spotify color-lyrics (premium-quality synced lyrics, but
// rate-limited per librespot session) → LRCLIB (free public DB,
// less coverage but generous quotas) → on-disk LRU cache for LRCLIB
// hits only (Spotify hits aren't cached — token rotates, not worth
// the disk).
package lyrics

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// Line is one timed lyric row. StartTimeMs may be empty for unsynced
// providers; callers should fall back to plain output in that case.
type Line struct {
	StartTimeMs string
	Words       string
}

// Lyrics is one fetched lyric set. Synced=true means timestamps are
// reliable and a real .lrc file should be written.
type Lyrics struct {
	Synced bool
	Lines  []Line
}

// Provider fetches lyrics for one track. Implementations must return
// (nil, ErrNotFound) for tracks the provider doesn't have, and
// (nil, ErrRateLimited) when the upstream throttles them — the Chain
// uses both signals to fall through.
type Provider interface {
	Get(ctx context.Context, q Query) (*Lyrics, error)
}

// Query is the metadata needed by every provider. SpotifyTrackID is
// only honored by the Spotify provider; LRCLIB needs the textual
// metadata. Duration is in seconds (LRCLIB's preferred unit).
type Query struct {
	SpotifyTrackID string
	Title          string
	Artist         string
	Album          string
	DurationSec    int
}

var (
	ErrNotFound    = errors.New("lyrics: not found")
	ErrRateLimited = errors.New("lyrics: rate limited")
	ErrNoProvider  = errors.New("lyrics: no provider matched")
)

// Write emits an .lrc file at path. Synced lyrics get LRC timestamps;
// unsynced lyrics get plain text lines.
func Write(path string, lyr *Lyrics) error {
	if lyr == nil || len(lyr.Lines) == 0 {
		return nil
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, line := range lyr.Lines {
		if lyr.Synced && line.StartTimeMs != "" {
			ms := parseInt(line.StartTimeMs)
			mm := ms / 60000
			ss := (ms % 60000) / 1000
			cs := (ms % 1000) / 10
			fmt.Fprintf(f, "[%02d:%02d.%02d]%s\n", mm, ss, cs, line.Words)
		} else {
			fmt.Fprintln(f, line.Words)
		}
	}
	return nil
}

func parseInt(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}
