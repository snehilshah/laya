package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Gateway is the gw-light.php RPC client. All methods require an ARL.
type Gateway struct {
	ARL       string
	HTTP      *http.Client
	UserAgent string
	current   *User
	apiToken  string // checkForm token, refreshed lazily
	mu        sync.Mutex
	cookieJar []*http.Cookie
}

const (
	gatewayURL = "https://www.deezer.com/ajax/gw-light.php"
	defaultUA  = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
)

// NewGateway builds an unauthenticated client. Call Login to bind an ARL.
func NewGateway(arl string) *Gateway {
	return &Gateway{
		ARL:       arl,
		HTTP:      &http.Client{Timeout: 30 * time.Second},
		UserAgent: defaultUA,
	}
}

// Login fetches the current user (sets license_token + checkForm).
// Required before any track/album/playlist call.
func (g *Gateway) Login(ctx context.Context) (*User, error) {
	if g.ARL == "" {
		return nil, errors.New("deemix: ARL is empty (run `laya-deezer -arl <token>`)")
	}
	var resp struct {
		Results struct {
			USER struct {
				USER_ID   json.Number `json:"USER_ID"`
				BLOG_NAME string      `json:"BLOG_NAME"`
				OPTIONS   struct {
					LicenseToken string `json:"license_token"`
					WebHQ        bool   `json:"web_hq"`
					WebLossless  bool   `json:"web_lossless"`
				} `json:"OPTIONS"`
			} `json:"USER"`
			COUNTRY   string `json:"COUNTRY"`
			CHECKFORM string `json:"checkForm"`
		} `json:"results"`
	}
	if err := g.call(ctx, "deezer.getUserData", "null", nil, &resp); err != nil {
		return nil, fmt.Errorf("getUserData: %w", err)
	}
	id, _ := resp.Results.USER.USER_ID.Int64()
	if id == 0 {
		return nil, errors.New("deemix: ARL rejected by Deezer (USER_ID=0). Re-grab the ARL cookie from your browser.")
	}
	u := &User{
		ID:                id,
		Name:              resp.Results.USER.BLOG_NAME,
		Country:           resp.Results.COUNTRY,
		LicenseToken:      resp.Results.USER.OPTIONS.LicenseToken,
		CheckForm:         resp.Results.CHECKFORM,
		CanStreamHQ:       resp.Results.USER.OPTIONS.WebHQ,
		CanStreamLossless: resp.Results.USER.OPTIONS.WebLossless,
	}
	g.mu.Lock()
	g.current = u
	g.apiToken = u.CheckForm
	g.mu.Unlock()
	return u, nil
}

// CurrentUser returns the cached login result. Returns nil before Login.
func (g *Gateway) CurrentUser() *User {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.current
}

// GetTrack fetches a single track. The gateway returns rich metadata
// including TrackToken/MD5/MediaVersion needed for the stream call.
func (g *Gateway) GetTrack(ctx context.Context, trackID string) (*Track, error) {
	body, err := json.Marshal(map[string]string{"sng_id": trackID})
	if err != nil {
		return nil, err
	}
	var raw struct {
		Results gwTrack `json:"results"`
		Error   gwError `json:"error"`
	}
	if err := g.call(ctx, "song.getData", "", body, &raw); err != nil {
		return nil, err
	}
	if msg := raw.Error.message(); msg != "" {
		return nil, fmt.Errorf("song.getData: %s", msg)
	}
	return raw.Results.toTrack(), nil
}

// GetTrackWithFallback retrieves a track, retrying via Deezer's
// alternative-track mechanism if the primary is geo/license locked.
func (g *Gateway) GetTrackWithFallback(ctx context.Context, trackID string) (*Track, error) {
	body, err := json.Marshal(map[string]any{
		"sng_id": trackID,
	})
	if err != nil {
		return nil, err
	}
	var raw struct {
		Results gwTrack `json:"results"`
		Error   gwError `json:"error"`
	}
	if err := g.call(ctx, "song.getDataWithFallback", "", body, &raw); err != nil {
		// Some accounts/regions don't expose this method — fall back.
		return g.GetTrack(ctx, trackID)
	}
	if msg := raw.Error.message(); msg != "" {
		return g.GetTrack(ctx, trackID)
	}
	return raw.Results.toTrack(), nil
}

// AlbumTracks returns full track list for an album.
func (g *Gateway) AlbumTracks(ctx context.Context, albumID string) ([]*Track, error) {
	body, err := json.Marshal(map[string]any{
		"alb_id": albumID,
		"nb":     -1, // all
		"start":  0,
		"lang":   "en",
	})
	if err != nil {
		return nil, err
	}
	var raw struct {
		Results struct {
			Data []gwTrack `json:"data"`
		} `json:"results"`
		Error gwError `json:"error"`
	}
	if err := g.call(ctx, "song.getListByAlbum", "", body, &raw); err != nil {
		return nil, err
	}
	if msg := raw.Error.message(); msg != "" {
		return nil, fmt.Errorf("song.getListByAlbum: %s", msg)
	}
	out := make([]*Track, 0, len(raw.Results.Data))
	for i := range raw.Results.Data {
		out = append(out, raw.Results.Data[i].toTrack())
	}
	return out, nil
}

// LyricLine is one timed line from song.getLyrics.
type LyricLine struct {
	StartTimeMs int64
	Words       string
	Synced      bool
}

// Lyrics fetches lyrics for a track. Returns (nil, nil) if Deezer
// has none for the track (most tracks).
func (g *Gateway) Lyrics(ctx context.Context, trackID string) ([]LyricLine, error) {
	body, err := json.Marshal(map[string]string{"sng_id": trackID})
	if err != nil {
		return nil, err
	}
	var raw struct {
		Results struct {
			LyricsText string `json:"LYRICS_TEXT"`
			LyricsSync []struct {
				LRCTimestamp string `json:"lrc_timestamp"`
				Milliseconds string `json:"milliseconds"`
				Line         string `json:"line"`
			} `json:"LYRICS_SYNC_JSON"`
		} `json:"results"`
		Error gwError `json:"error"`
	}
	if err := g.call(ctx, "song.getLyrics", "", body, &raw); err != nil {
		return nil, err
	}
	if msg := raw.Error.message(); msg != "" {
		return nil, nil // no lyrics is fine
	}
	if len(raw.Results.LyricsSync) > 0 {
		out := make([]LyricLine, 0, len(raw.Results.LyricsSync))
		for _, s := range raw.Results.LyricsSync {
			if s.Line == "" {
				continue
			}
			ms, _ := strconv.ParseInt(s.Milliseconds, 10, 64)
			out = append(out, LyricLine{StartTimeMs: ms, Words: s.Line, Synced: true})
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	if raw.Results.LyricsText != "" {
		var out []LyricLine
		for _, line := range strings.Split(raw.Results.LyricsText, "\n") {
			out = append(out, LyricLine{Words: line})
		}
		return out, nil
	}
	return nil, nil
}

// Search runs an authenticated search through gw-light and returns a
// public-API-shaped payload (so the web app can consume the same shape
// regardless of which backend served the search).
//
// The public api.deezer.com/search/* endpoint silently returns empty
// "data" arrays when called from regions where Deezer is not licensed
// (e.g. India). The authenticated gateway honors the ARL's region.
//
// kind ∈ {"track", "album", "artist", "playlist"} — mapped to the
// gateway's TRACK/ALBUM/ARTIST/PLAYLIST output filter.
func (g *Gateway) Search(ctx context.Context, kind, query string, limit int) (json.RawMessage, error) {
	if limit <= 0 {
		limit = 25
	}
	output := strings.ToUpper(strings.TrimSpace(kind))
	if output == "" {
		output = "TRACK"
	}
	body, err := json.Marshal(map[string]any{
		"query":  query,
		"start":  0,
		"nb":     limit,
		"output": output,
		"filter": "ALL",
	})
	if err != nil {
		return nil, err
	}
	var raw struct {
		Results struct {
			Data []gwTrack `json:"data"`
		} `json:"results"`
		Error gwError `json:"error"`
	}
	if err := g.call(ctx, "search.music", "", body, &raw); err != nil {
		return nil, err
	}
	if msg := raw.Error.message(); msg != "" {
		return nil, fmt.Errorf("search.music: %s", msg)
	}
	// Translate gateway shape -> public API shape expected by the web.
	type pubArtist struct {
		Name string `json:"name"`
	}
	type pubAlbum struct {
		Title       string `json:"title"`
		CoverMedium string `json:"cover_medium"`
	}
	type pubTrack struct {
		ID       string    `json:"id"`
		Title    string    `json:"title"`
		Artist   pubArtist `json:"artist"`
		Album    pubAlbum  `json:"album"`
		Duration int       `json:"duration"`
		Link     string    `json:"link"`
	}
	items := make([]pubTrack, 0, len(raw.Results.Data))
	for _, t := range raw.Results.Data {
		dur, _ := strconv.Atoi(t.DurationStr)
		cover := ""
		if t.AlbPicture != "" {
			cover = "https://e-cdns-images.dzcdn.net/images/cover/" + t.AlbPicture + "/250x250-000000-80-0-0.jpg"
		}
		items = append(items, pubTrack{
			ID:       t.SngID,
			Title:    t.SngTitle,
			Artist:   pubArtist{Name: t.ArtName},
			Album:    pubAlbum{Title: t.AlbTitle, CoverMedium: cover},
			Duration: dur,
			Link:     "https://www.deezer.com/track/" + t.SngID,
		})
	}
	return json.Marshal(map[string]any{"data": items, "total": len(items)})
}

// PlaylistTracks paginates a playlist's tracks.
func (g *Gateway) PlaylistTracks(ctx context.Context, playlistID string) ([]*Track, error) {
	body, err := json.Marshal(map[string]any{
		"playlist_id": playlistID,
		"nb":          -1,
		"start":       0,
		"lang":        "en",
	})
	if err != nil {
		return nil, err
	}
	var raw struct {
		Results struct {
			Data []gwTrack `json:"data"`
		} `json:"results"`
		Error gwError `json:"error"`
	}
	if err := g.call(ctx, "playlist.getSongs", "", body, &raw); err != nil {
		return nil, err
	}
	if msg := raw.Error.message(); msg != "" {
		return nil, fmt.Errorf("playlist.getSongs: %s", msg)
	}
	out := make([]*Track, 0, len(raw.Results.Data))
	for i := range raw.Results.Data {
		out = append(out, raw.Results.Data[i].toTrack())
	}
	return out, nil
}

// call posts a JSON-RPC request to gw-light.php. tokenOverride lets
// us pass "null" on the first deezer.getUserData call.
func (g *Gateway) call(ctx context.Context, method, tokenOverride string, body []byte, out any) error {
	token := tokenOverride
	if token == "" {
		g.mu.Lock()
		token = g.apiToken
		g.mu.Unlock()
	}
	q := url.Values{
		"method":      {method},
		"input":       {"3"},
		"api_version": {"1.0"},
		"api_token":   {token},
	}
	bodyReader := bytes.NewReader(body)
	if body == nil {
		bodyReader = bytes.NewReader([]byte("{}"))
	}
	req, err := http.NewRequestWithContext(ctx, "POST", gatewayURL+"?"+q.Encode(), bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", g.UserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.AddCookie(&http.Cookie{Name: "arl", Value: g.ARL})
	for _, c := range g.cookies() {
		req.AddCookie(c)
	}
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("gateway %s: status %d: %s", method, resp.StatusCode, truncate(string(b), 200))
	}
	g.absorbCookies(resp.Cookies())
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(respBody, out)
}

func (g *Gateway) cookies() []*http.Cookie {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]*http.Cookie, len(g.cookieJar))
	copy(out, g.cookieJar)
	return out
}

func (g *Gateway) absorbCookies(cs []*http.Cookie) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range cs {
		// Replace existing by name; append otherwise.
		replaced := false
		for i, e := range g.cookieJar {
			if e.Name == c.Name {
				g.cookieJar[i] = c
				replaced = true
				break
			}
		}
		if !replaced {
			g.cookieJar = append(g.cookieJar, c)
		}
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated)"
}

// ---- gateway response shapes ----

type gwTrack struct {
	SngID        string          `json:"SNG_ID"`
	SngTitle     string          `json:"SNG_TITLE"`
	ArtName      string          `json:"ART_NAME"`
	Artists      []gwArtist      `json:"ARTISTS"`
	AlbTitle     string          `json:"ALB_TITLE"`
	AlbPicture   string          `json:"ALB_PICTURE"`
	DurationStr  string          `json:"DURATION"`
	TrackNumber  string          `json:"TRACK_NUMBER"`
	DiscNumber   string          `json:"DISK_NUMBER"`
	ISRC         string          `json:"ISRC"`
	PhysicalDate string          `json:"PHYSICAL_RELEASE_DATE"`
	TrackToken   string          `json:"TRACK_TOKEN"`
	MD5Origin    string          `json:"MD5_ORIGIN"`
	MediaVersion string          `json:"MEDIA_VERSION"`
	FallbackID   string          `json:"FALLBACK,omitempty"`
	Filesizes    gwFilesizes     `json:",inline"` // see UnmarshalJSON
	Raw          json.RawMessage `json:"-"`
}

type gwArtist struct {
	ArtName string `json:"ART_NAME"`
}

type gwFilesizes struct {
	FLAC    int64
	MP3_320 int64
	MP3_128 int64
	MP3_64  int64
}

// gwError is the Deezer gateway's "error" field. On success Deezer
// returns an empty JSON array (`[]`); on failure an object like
// `{"VALID_TOKEN_REQUIRED":"Invalid CSRF token"}`. We accept both.
type gwError map[string]string

func (e *gwError) UnmarshalJSON(b []byte) error {
	t := bytes.TrimSpace(b)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) || bytes.Equal(t, []byte("[]")) {
		*e = nil
		return nil
	}
	if t[0] == '[' {
		// Non-empty array form — unknown shape, ignore but don't fail.
		*e = nil
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(t, &m); err != nil {
		// Best-effort: try map[string]any then stringify.
		var raw map[string]any
		if err2 := json.Unmarshal(t, &raw); err2 != nil {
			return err
		}
		m = make(map[string]string, len(raw))
		for k, v := range raw {
			m[k] = fmt.Sprint(v)
		}
	}
	*e = m
	return nil
}

func (e gwError) message() string {
	if len(e) == 0 {
		return ""
	}
	for _, v := range e {
		return v
	}
	return ""
}

// UnmarshalJSON parses gwTrack while pulling the FILESIZE_* fields
// from the same object level into the embedded Filesizes struct.
func (t *gwTrack) UnmarshalJSON(b []byte) error {
	// Decode into a flat map, then walk it.
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	asString := func(k string) string {
		raw, ok := m[k]
		if !ok {
			return ""
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		var n json.Number
		if json.Unmarshal(raw, &n) == nil {
			return n.String()
		}
		return strings.TrimSpace(string(raw))
	}
	asInt := func(k string) int64 {
		s := asString(k)
		if s == "" {
			return 0
		}
		v, _ := strconv.ParseInt(s, 10, 64)
		return v
	}
	t.SngID = asString("SNG_ID")
	t.SngTitle = asString("SNG_TITLE")
	t.ArtName = asString("ART_NAME")
	t.AlbTitle = asString("ALB_TITLE")
	t.AlbPicture = asString("ALB_PICTURE")
	t.DurationStr = asString("DURATION")
	t.TrackNumber = asString("TRACK_NUMBER")
	t.DiscNumber = asString("DISK_NUMBER")
	t.ISRC = asString("ISRC")
	t.PhysicalDate = asString("PHYSICAL_RELEASE_DATE")
	t.TrackToken = asString("TRACK_TOKEN")
	t.MD5Origin = asString("MD5_ORIGIN")
	t.MediaVersion = asString("MEDIA_VERSION")
	t.FallbackID = asString("FALLBACK")
	t.Filesizes.FLAC = asInt("FILESIZE_FLAC")
	t.Filesizes.MP3_320 = asInt("FILESIZE_MP3_320")
	t.Filesizes.MP3_128 = asInt("FILESIZE_MP3_128")
	t.Filesizes.MP3_64 = asInt("FILESIZE_MP3_64")
	if raw, ok := m["ARTISTS"]; ok {
		_ = json.Unmarshal(raw, &t.Artists)
	}
	return nil
}

func (t *gwTrack) toTrack() *Track {
	all := make([]string, 0, len(t.Artists))
	for _, a := range t.Artists {
		if a.ArtName != "" {
			all = append(all, a.ArtName)
		}
	}
	if len(all) == 0 && t.ArtName != "" {
		all = []string{t.ArtName}
	}
	duration, _ := strconv.Atoi(t.DurationStr)
	tn, _ := strconv.Atoi(t.TrackNumber)
	dn, _ := strconv.Atoi(t.DiscNumber)
	return &Track{
		ID:           t.SngID,
		Title:        t.SngTitle,
		Artist:       t.ArtName,
		AllArtists:   all,
		Album:        t.AlbTitle,
		AlbumArtist:  firstOr(all, t.ArtName),
		AlbumCoverID: t.AlbPicture,
		DurationSec:  duration,
		TrackNumber:  tn,
		DiscNumber:   dn,
		ISRC:         t.ISRC,
		ReleaseDate:  t.PhysicalDate,
		TrackToken:   t.TrackToken,
		MD5Origin:    t.MD5Origin,
		MediaVersion: t.MediaVersion,
		FallbackID:   t.FallbackID,
		Filesizes: map[Format]int64{
			FormatFLAC:    t.Filesizes.FLAC,
			FormatMP3_320: t.Filesizes.MP3_320,
			FormatMP3_128: t.Filesizes.MP3_128,
			FormatMP3_64:  t.Filesizes.MP3_64,
		},
	}
}

func firstOr(s []string, fallback string) string {
	if len(s) > 0 {
		return s[0]
	}
	return fallback
}
