package serve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	librespot "github.com/devgianlu/go-librespot"
	"github.com/devgianlu/go-librespot/player"
	"github.com/devgianlu/go-librespot/session"

	"github.com/snehilshah/laya/services/api/internal/auth"
	"github.com/snehilshah/laya/services/api/internal/download"
	"github.com/snehilshah/laya/services/api/internal/lyrics"
	"github.com/snehilshah/laya/services/api/internal/spotifyurl"
	"github.com/snehilshah/laya/services/api/internal/transcode"
	"github.com/snehilshah/laya/services/api/internal/webapi"
	"github.com/snehilshah/laya/services/api/internal/webauth"
)

// SpotifyHandlers wires the Spotify subset under /api/spotify/*.
//
// Auth model: every request carries credentials in headers. The
// server does NOT persist them.
type SpotifyHandlers struct {
	Log  librespot.Logger
	Jobs *JobStore
}

func (h *SpotifyHandlers) Register(mux *http.ServeMux) {
	if h.Jobs == nil {
		h.Jobs = NewJobStore()
	}
	mux.HandleFunc("/api/spotify/me", h.handleMe)
	mux.HandleFunc("/api/spotify/search", h.handleSearch)
	mux.HandleFunc("/api/spotify/download", h.handleDownload)
	mux.HandleFunc("/api/spotify/playlist", h.handlePlaylist)
	h.Jobs.Register(mux, "spotify")
}

type spotifyCreds struct {
	username string
	blob     []byte
	deviceID string
	clientID string // optional
}

// credsFromHeaders pulls credentials from headers. client_id is
// optional — when absent the server falls back to the librespot
// session's bearer token for Web API (rate-limited globally).
func credsFromHeaders(r *http.Request) (*spotifyCreds, error) {
	c := &spotifyCreds{
		username: strings.TrimSpace(r.Header.Get("X-Spotify-Username")),
		deviceID: strings.TrimSpace(r.Header.Get("X-Spotify-Device-ID")),
		clientID: strings.TrimSpace(r.Header.Get("X-Spotify-Client-ID")),
	}
	credsB64 := strings.TrimSpace(r.Header.Get("X-Spotify-Creds"))
	var missing []string
	if c.username == "" {
		missing = append(missing, "X-Spotify-Username")
	}
	if credsB64 == "" {
		missing = append(missing, "X-Spotify-Creds")
	}
	if c.deviceID == "" {
		missing = append(missing, "X-Spotify-Device-ID")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required headers: %s", strings.Join(missing, ", "))
	}
	blob, err := base64.StdEncoding.DecodeString(credsB64)
	if err != nil {
		return nil, fmt.Errorf("X-Spotify-Creds is not valid base64: %w", err)
	}
	c.blob = blob
	return c, nil
}

func (h *SpotifyHandlers) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, _, err := h.openSession(r.Context(), r)
	if err != nil {
		WriteErrFromGo(w, http.StatusUnauthorized, "spotify_auth", err)
		return
	}
	defer sess.Close()
	WriteJSON(w, 200, map[string]string{"username": sess.Username()})
}

func (h *SpotifyHandlers) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		WriteErr(w, http.StatusBadRequest, "bad_request", "q parameter required")
		return
	}
	kind := r.URL.Query().Get("type")
	if kind == "" {
		kind = "track,album,artist,playlist"
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 25)

	sess, api, err := h.openSession(r.Context(), r)
	if err != nil {
		WriteErrFromGo(w, http.StatusUnauthorized, "spotify_auth", err)
		return
	}
	defer sess.Close()

	res, err := api.Search(r.Context(), q, kind, limit)
	if err != nil {
		WriteErrFromGo(w, http.StatusBadGateway, "spotify_search", err)
		return
	}
	WriteJSON(w, 200, res)
}

type spotifyDownloadReq struct {
	URL      string `json:"url"`
	Format   string `json:"format"`
	Bitrate  int    `json:"bitrate"`
	Lyrics   bool   `json:"lyrics"`
	Realtime bool   `json:"realtime"`
}

func (h *SpotifyHandlers) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	var req spotifyDownloadReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_json", err)
		return
	}
	ref, err := spotifyurl.Parse(req.URL)
	if err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_url", err)
		return
	}
	if ref.Kind != spotifyurl.KindTrack {
		WriteErr(w, http.StatusBadRequest, "unsupported_url",
			"only single tracks via /download; use /api/spotify/playlist for playlists/albums")
		return
	}
	// Validate creds early so the user sees a 401 before a job_id is
	// minted. Open + close — actual download opens its own session.
	creds, err := credsFromHeaders(r)
	if err != nil {
		WriteErrFromGo(w, http.StatusUnauthorized, "spotify_auth", err)
		return
	}

	format := transcode.Format(strings.ToLower(req.Format))
	if format == "" {
		format = transcode.FormatOGG
	}
	if err := transcode.CheckEncoder(format); err != nil {
		WriteErrFromGo(w, http.StatusInternalServerError, "encoder_missing", err)
		return
	}

	job, err := h.Jobs.New(r.Context(), "spotify", req.URL, string(format),
		h.runTrack(creds, format, req.Bitrate, req.Lyrics, req.Realtime, ref.ID, nil))
	if err != nil {
		WriteErrFromGo(w, http.StatusInternalServerError, "job_start", err)
		return
	}
	writeJobAck(w, job)
}

// runTrack returns a job runner that opens a fresh session, fetches
// metadata, and downloads a single Spotify track. Used by both
// handleDownload (one track) and handlePlaylist (N tracks).
func (h *SpotifyHandlers) runTrack(creds *spotifyCreds, format transcode.Format, bitrate int,
	wantLyrics, realtime bool, trackID string, extra map[string]string) func(context.Context, *Job) error {
	return func(ctx context.Context, j *Job) error {
		sess, api, err := h.openSessionWithCreds(ctx, creds)
		if err != nil {
			return fmt.Errorf("auth: %w", err)
		}
		defer sess.Close()

		country := "US"
		if me, merr := api.Me(ctx); merr == nil && me.Country != "" {
			country = me.Country
		}
		p, perr := player.NewPlayer(&player.Options{
			Log:         h.Log,
			Spclient:    sess.Spclient(),
			AudioKey:    sess.AudioKey(),
			Events:      sess.Events(),
			CountryCode: func() string { return country },
		})
		if perr != nil {
			return fmt.Errorf("player init: %w", perr)
		}
		defer p.Close()

		if t, terr := api.Track(ctx, trackID); terr == nil {
			j.Update(func(s *JobSnapshot) {
				s.Title = t.Name
				s.Album = t.Album.Name
				if len(t.Artists) > 0 {
					s.Artist = t.Artists[0].Name
				}
			})
		}

		dlOpts := download.Options{
			OutputDir:   j.TmpDir(),
			Format:      format,
			BitrateKb:   bitrate,
			SkipExist:   false,
			WriteLyrics: wantLyrics,
			RealTime:    realtime,
			Log:         h.Log,
			Lyrics:      lyrics.NewLRCLIB(h.Log),
			OnProgress: func(stage string, done, total int64, note string) {
				pct := -1.0
				if total > 0 {
					pct = float64(done) / float64(total)
					if pct > 1 {
						pct = 1
					}
				}
				j.ReportProgress(Progress{Bytes: done, Total: total, Percent: pct, Stage: stage, Note: note})
			},
		}
		mgr := download.NewManager(sess, api, p, dlOpts)
		if err := mgr.Track(ctx, trackID, extra); err != nil {
			return err
		}
		out := findOnly(j.TmpDir(), "."+string(format))
		if out == "" {
			return fmt.Errorf("encoded file not found")
		}
		j.SetFilePath(out)
		return nil
	}
}

type spotifyPlaylistReq struct {
	URL      string `json:"url"`
	Format   string `json:"format"`
	Bitrate  int    `json:"bitrate"`
	Lyrics   bool   `json:"lyrics"`
	Realtime bool   `json:"realtime"`
}

// handlePlaylist resolves a Spotify playlist/album URL and spawns one
// job per track. Returns {playlist:{id,name,total}, jobs:[...]}.
func (h *SpotifyHandlers) handlePlaylist(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	var req spotifyPlaylistReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_json", err)
		return
	}
	ref, err := spotifyurl.Parse(req.URL)
	if err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_url", err)
		return
	}
	creds, err := credsFromHeaders(r)
	if err != nil {
		WriteErrFromGo(w, http.StatusUnauthorized, "spotify_auth", err)
		return
	}
	format := transcode.Format(strings.ToLower(req.Format))
	if format == "" {
		format = transcode.FormatOGG
	}
	if err := transcode.CheckEncoder(format); err != nil {
		WriteErrFromGo(w, http.StatusInternalServerError, "encoder_missing", err)
		return
	}

	// Resolve track list once. This opens a temporary session — we
	// close it immediately; each child job opens its own.
	sess, api, err := h.openSessionWithCreds(r.Context(), creds)
	if err != nil {
		WriteErrFromGo(w, http.StatusUnauthorized, "spotify_auth", err)
		return
	}
	defer sess.Close()

	type child struct {
		ID    string
		Name  string
		Album string
	}
	var (
		groupName  string
		groupID    = ref.ID
		groupKind  = string(ref.Kind)
		groupTotal int
		picks      []child
	)
	switch ref.Kind {
	case spotifyurl.KindPlaylist:
		pl, tracks, perr := api.Playlist(r.Context(), ref.ID)
		if perr != nil {
			WriteErrFromGo(w, http.StatusBadGateway, "spotify_playlist", perr)
			return
		}
		groupName = pl.Name
		groupTotal = len(tracks)
		for _, t := range tracks {
			picks = append(picks, child{ID: t.ID, Name: t.Name, Album: t.Album.Name})
		}
	case spotifyurl.KindAlbum:
		alb, tracks, aerr := api.AlbumWithTracks(r.Context(), ref.ID)
		if aerr != nil {
			WriteErrFromGo(w, http.StatusBadGateway, "spotify_album", aerr)
			return
		}
		groupName = alb.Name
		groupTotal = len(tracks)
		for _, t := range tracks {
			picks = append(picks, child{ID: t.ID, Name: t.Name, Album: alb.Name})
		}
	default:
		WriteErr(w, http.StatusBadRequest, "unsupported_kind",
			"only playlists and albums supported on /playlist; got "+string(ref.Kind))
		return
	}
	if len(picks) == 0 {
		WriteErr(w, http.StatusBadRequest, "empty_playlist", "playlist contained no tracks")
		return
	}

	type ackJob struct {
		JobID     string `json:"job_id"`
		Title     string `json:"title"`
		EventsURL string `json:"events_url"`
		FileURL   string `json:"file_url"`
		StatusURL string `json:"status_url"`
	}
	out := make([]ackJob, 0, len(picks))
	for i, p := range picks {
		extra := map[string]string{
			"playlist":     groupName,
			"playlist_num": fmt.Sprintf("%03d", i+1),
			"album_num":    fmt.Sprintf("%02d", i+1),
		}
		runner := h.runTrack(creds, format, req.Bitrate, req.Lyrics, req.Realtime, p.ID, extra)
		trackURL := "https://open.spotify.com/track/" + p.ID
		j, jerr := h.Jobs.New(r.Context(), "spotify", trackURL, string(format), runner)
		if jerr != nil {
			WriteErrFromGo(w, http.StatusInternalServerError, "job_start", jerr)
			return
		}
		// Seed snapshot with metadata we already know so the sidebar
		// shows real titles instantly instead of "queued…".
		j.Update(func(s *JobSnapshot) {
			s.Title = p.Name
			s.Album = p.Album
		})
		base := "/api/spotify/jobs/" + j.Snapshot().ID
		out = append(out, ackJob{
			JobID:     j.Snapshot().ID,
			Title:     p.Name,
			EventsURL: base + "/events",
			FileURL:   base + "/file",
			StatusURL: base,
		})
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{
		"playlist": map[string]any{
			"id":    groupID,
			"name":  groupName,
			"kind":  groupKind,
			"total": groupTotal,
		},
		"jobs": out,
	})
}

func writeJobAck(w http.ResponseWriter, j *Job) {
	sn := j.Snapshot()
	base := "/api/" + sn.Service + "/jobs/" + sn.ID
	WriteJSON(w, http.StatusAccepted, map[string]string{
		"job_id":     sn.ID,
		"status_url": base,
		"events_url": base + "/events",
		"file_url":   base + "/file",
		"status":     sn.Status,
	})
}

func (h *SpotifyHandlers) openSession(ctx context.Context, r *http.Request) (*session.Session, *webapi.Client, error) {
	creds, err := credsFromHeaders(r)
	if err != nil {
		return nil, nil, err
	}
	return h.openSessionWithCreds(ctx, creds)
}

func (h *SpotifyHandlers) openSessionWithCreds(ctx context.Context, creds *spotifyCreds) (*session.Session, *webapi.Client, error) {
	rawSess, err := auth.LoginFromBlob(ctx, auth.BlobLogin{
		Log:      h.Log,
		Username: creds.username,
		Data:     creds.blob,
		DeviceID: creds.deviceID,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("session: %w", err)
	}
	var ts webapi.TokenSource
	if creds.clientID != "" {
		tmpCache := filepath.Join(os.TempDir(), "laya-spotify-webauth-"+creds.deviceID+".json")
		wauth, werr := webauth.New(webauth.Options{
			ClientID:  creds.clientID,
			CachePath: tmpCache,
		})
		if werr != nil {
			rawSess.Close()
			return nil, nil, werr
		}
		ts = wauth
	}
	return rawSess, webapi.New(rawSess, ts, h.Log), nil
}

func streamFile(w http.ResponseWriter, path string) {
	f, err := os.Open(path)
	if err != nil {
		WriteErrFromGo(w, http.StatusInternalServerError, "open_file", err)
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		WriteErrFromGo(w, http.StatusInternalServerError, "stat_file", err)
		return
	}
	base := filepath.Base(path)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+base+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	http.ServeContent(w, &http.Request{Method: "GET", URL: nil}, base, time.Time{}, f)
}

func findOnly(dir, suffix string) string {
	var found string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, suffix) {
			found = p
		}
		return nil
	})
	return found
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}
