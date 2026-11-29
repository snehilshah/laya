package lyrics

import (
	"context"
	"strconv"
)

// DeezerSource is the interface DeezerProvider needs from the
// gateway. Implemented by *internal/deemix/api.Gateway. Stub
// abstraction so the lyrics package doesn't import deemix/api
// (which would cycle once api wants a Logger).
type DeezerSource interface {
	Lyrics(ctx context.Context, trackID string) ([]DeezerLine, error)
}

// DeezerLine mirrors api.LyricLine without the dependency.
type DeezerLine struct {
	StartTimeMs int64
	Words       string
	Synced      bool
}

// DeezerProvider adapts a DeezerSource into a lyrics.Provider. It
// uses the Spotify track ID field of the Query — except for Deemix
// CLIs, where the caller stashes the Deezer track ID in
// SpotifyTrackID. Slightly hacky; could split fields later.
type DeezerProvider struct {
	Source   DeezerSource
	DeezerID func(q Query) string // resolver, since Query is shared
}

func (p *DeezerProvider) Get(ctx context.Context, q Query) (*Lyrics, error) {
	id := ""
	if p.DeezerID != nil {
		id = p.DeezerID(q)
	}
	if id == "" {
		id = q.SpotifyTrackID
	}
	if id == "" {
		return nil, ErrNotFound
	}
	lines, err := p.Source.Lyrics(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, ErrNotFound
	}
	out := &Lyrics{}
	for _, l := range lines {
		if l.Synced {
			out.Synced = true
		}
		ll := Line{Words: l.Words}
		if l.Synced {
			ll.StartTimeMs = strconv.FormatInt(l.StartTimeMs, 10)
		}
		out.Lines = append(out.Lines, ll)
	}
	return out, nil
}
