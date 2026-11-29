// Package spotifyurl parses Spotify URIs and open.spotify.com URLs.
package spotifyurl

import (
	"fmt"
	"regexp"
)

type Kind string

const (
	KindTrack    Kind = "track"
	KindAlbum    Kind = "album"
	KindPlaylist Kind = "playlist"
	KindArtist   Kind = "artist"
	KindEpisode  Kind = "episode"
	KindShow     Kind = "show"
)

type Ref struct {
	Kind Kind
	ID   string
}

var (
	uriRe = regexp.MustCompile(`^spotify:(track|album|playlist|artist|episode|show):([0-9a-zA-Z]{22})$`)
	urlRe = regexp.MustCompile(`^(?:https?://)?open\.spotify\.com/(?:intl-[a-z]+/)?(track|album|playlist|artist|episode|show)/([0-9a-zA-Z]{22})(?:[?#].*)?$`)
)

func Parse(s string) (*Ref, error) {
	if m := uriRe.FindStringSubmatch(s); m != nil {
		return &Ref{Kind: Kind(m[1]), ID: m[2]}, nil
	}
	if m := urlRe.FindStringSubmatch(s); m != nil {
		return &Ref{Kind: Kind(m[1]), ID: m[2]}, nil
	}
	return nil, fmt.Errorf("not a Spotify URL: %s", s)
}
