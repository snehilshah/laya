package tui

import "github.com/snehilshah/laya/services/api/internal/webapi"

// hit is one selectable entry shown in the results list. Tracks,
// albums, artists, playlists, or a manually pasted URL all collapse
// into this shape.
type hit struct {
	Kind     string // "track" | "album" | "artist" | "playlist"
	ID       string
	Name     string
	Subtitle string // artist names / owner / etc.
}

func (h hit) label() string {
	if h.Subtitle != "" {
		return h.Name + " — " + h.Subtitle
	}
	return h.Name
}

func hitsFromSearch(r *webapi.SearchResult) []hit {
	var out []hit
	for _, t := range r.Tracks.Items {
		out = append(out, hit{
			Kind:     "track",
			ID:       t.ID,
			Name:     t.Name,
			Subtitle: joinNames(t.Artists),
		})
	}
	for _, a := range r.Albums.Items {
		out = append(out, hit{
			Kind:     "album",
			ID:       a.ID,
			Name:     a.Name,
			Subtitle: joinNames(a.Artists),
		})
	}
	for _, a := range r.Artists.Items {
		out = append(out, hit{
			Kind: "artist",
			ID:   a.ID,
			Name: a.Name,
		})
	}
	return out
}

func joinNames(a []webapi.Artist) string {
	var s string
	for i, x := range a {
		if i > 0 {
			s += ", "
		}
		s += x.Name
	}
	return s
}
