package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Public wraps api.deezer.com. No auth required for read endpoints.
type Public struct {
	HTTP      *http.Client
	UserAgent string
}

const publicBase = "https://api.deezer.com"

func NewPublic() *Public {
	return &Public{
		HTTP:      &http.Client{Timeout: 15 * time.Second},
		UserAgent: defaultUA,
	}
}

// Search queries the public API for tracks/albums/etc.
//
//	kind ∈ {"track", "album", "artist", "playlist"}
func (p *Public) Search(ctx context.Context, kind, q string, limit int) (json.RawMessage, error) {
	if limit <= 0 {
		limit = 25
	}
	u := publicBase + "/search/" + kind + "?" + url.Values{
		"q":     {q},
		"limit": {strconv.Itoa(limit)},
	}.Encode()
	return p.fetch(ctx, u)
}

// Album fetches public album metadata. Combine with Gateway.AlbumTracks
// for streamable tracks.
func (p *Public) Album(ctx context.Context, id string) (*Album, error) {
	b, err := p.fetch(ctx, publicBase+"/album/"+id)
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID        json.Number `json:"id"`
		Title     string      `json:"title"`
		ArtistObj struct {
			Name string `json:"name"`
		} `json:"artist"`
		Cover     string `json:"cover_xl"`
		UPC       string `json:"upc"`
		NBTracks  int    `json:"nb_tracks"`
		ReleaseDt string `json:"release_date"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	return &Album{
		ID:          raw.ID.String(),
		Title:       raw.Title,
		Artist:      raw.ArtistObj.Name,
		ReleaseDate: raw.ReleaseDt,
		UPC:         raw.UPC,
		TotalTracks: raw.NBTracks,
	}, nil
}

// Playlist fetches public playlist metadata. Track list comes from
// Gateway.PlaylistTracks.
func (p *Public) Playlist(ctx context.Context, id string) (*Playlist, error) {
	b, err := p.fetch(ctx, publicBase+"/playlist/"+id)
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID      json.Number `json:"id"`
		Title   string      `json:"title"`
		Creator struct {
			Name string `json:"name"`
		} `json:"creator"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	return &Playlist{
		ID:    raw.ID.String(),
		Title: raw.Title,
		Owner: raw.Creator.Name,
	}, nil
}

func (p *Public) fetch(ctx context.Context, u string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", p.UserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("deezer public %s: status %d: %s", u, resp.StatusCode, truncate(string(b), 200))
	}
	return io.ReadAll(resp.Body)
}
