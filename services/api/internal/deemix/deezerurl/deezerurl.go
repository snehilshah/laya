// Package deezerurl parses Deezer URLs/URIs into (Kind, ID) refs.
//
// Accepts:
//
//	https://www.deezer.com/{country}/track/{id}
//	https://deezer.page.link/...     (NOT supported — short links)
//	deezer:track:{id}                (URI form, not standard but harmless)
package deezerurl

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

type Kind string

const (
	KindTrack    Kind = "track"
	KindAlbum    Kind = "album"
	KindPlaylist Kind = "playlist"
	KindArtist   Kind = "artist"
)

type Ref struct {
	Kind Kind
	ID   string
}

func Parse(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Ref{}, errors.New("empty url")
	}
	// URI form deezer:track:123
	if strings.HasPrefix(s, "deezer:") {
		parts := strings.Split(s, ":")
		if len(parts) != 3 {
			return Ref{}, fmt.Errorf("bad deezer URI: %q", s)
		}
		return refOf(parts[1], parts[2])
	}
	u, err := url.Parse(s)
	if err != nil {
		return Ref{}, err
	}
	// Path: /[country]/{kind}/{id} or /{kind}/{id}
	segs := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	for i := range segs {
		switch Kind(segs[i]) {
		case KindTrack, KindAlbum, KindPlaylist, KindArtist:
			if i+1 < len(segs) {
				return refOf(segs[i], segs[i+1])
			}
		}
	}
	return Ref{}, fmt.Errorf("no recognized kind in URL: %q", s)
}

func refOf(kind, id string) (Ref, error) {
	switch Kind(kind) {
	case KindTrack, KindAlbum, KindPlaylist, KindArtist:
		// Trim trailing query-string remnants.
		if i := strings.IndexAny(id, "?#"); i >= 0 {
			id = id[:i]
		}
		if id == "" {
			return Ref{}, fmt.Errorf("empty %s id", kind)
		}
		return Ref{Kind: Kind(kind), ID: id}, nil
	}
	return Ref{}, fmt.Errorf("unsupported kind: %q", kind)
}
