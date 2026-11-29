package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	librespot "github.com/devgianlu/go-librespot"

	"github.com/snehilshah/laya/services/api/internal/deemix/api"
	"github.com/snehilshah/laya/services/api/internal/deemix/deezerurl"
	"github.com/snehilshah/laya/services/api/internal/deemix/download"
	"github.com/snehilshah/laya/services/api/internal/lyrics"
	"github.com/snehilshah/laya/services/api/internal/transcode"
)

// DeemixHandlers wires Deezer endpoints under /api/deemix/*.
type DeemixHandlers struct {
	Log  librespot.Logger
	Jobs *JobStore
}

func (h *DeemixHandlers) Register(mux *http.ServeMux) {
	if h.Jobs == nil {
		h.Jobs = NewJobStore()
	}
	mux.HandleFunc("/api/deemix/me", h.handleMe)
	mux.HandleFunc("/api/deemix/search", h.handleSearch)
	mux.HandleFunc("/api/deemix/download", h.handleDownload)
	mux.HandleFunc("/api/deemix/playlist", h.handlePlaylist)
	h.Jobs.Register(mux, "deemix")
}

func arlFromHeader(r *http.Request) (string, error) {
	arl := r.Header.Get("X-Deemix-ARL")
	if arl == "" {
		return "", errMissingARL
	}
	return arl, nil
}

var errMissingARL = httpErr{http.StatusUnauthorized, "deemix_missing_arl", "X-Deemix-ARL header required"}

type httpErr struct {
	code int
	tag  string
	msg  string
}

func (e httpErr) Error() string { return e.msg }

func (h *DeemixHandlers) handleMe(w http.ResponseWriter, r *http.Request) {
	gw, err := h.openGateway(r.Context(), r)
	if err != nil {
		writeOpenErr(w, err)
		return
	}
	u := gw.CurrentUser()
	WriteJSON(w, 200, map[string]any{
		"username":            u.Name,
		"country":             u.Country,
		"can_stream_hq":       u.CanStreamHQ,
		"can_stream_lossless": u.CanStreamLossless,
	})
}

func (h *DeemixHandlers) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		WriteErr(w, http.StatusBadRequest, "bad_request", "q parameter required")
		return
	}
	kind := r.URL.Query().Get("type")
	if kind == "" {
		kind = "track"
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 25)
	// Use the authenticated gateway: the public Deezer API silently
	// returns empty data:[] when called from a region where Deezer is
	// not licensed (e.g. India). The ARL gives us the user's region.
	gw, err := h.openGateway(r.Context(), r)
	if err != nil {
		writeOpenErr(w, err)
		return
	}
	res, err := gw.Search(r.Context(), kind, q, limit)
	if err != nil {
		WriteErrFromGo(w, http.StatusBadGateway, "deemix_search", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write(res)
}

type deemixDownloadReq struct {
	URL      string `json:"url"`
	Format   string `json:"format"`
	Lyrics   bool   `json:"lyrics"`
	Realtime bool   `json:"realtime"`
}

func (h *DeemixHandlers) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	var req deemixDownloadReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_json", err)
		return
	}
	ref, err := deezerurl.Parse(req.URL)
	if err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_url", err)
		return
	}
	if ref.Kind != deezerurl.KindTrack {
		WriteErr(w, http.StatusBadRequest, "unsupported_url",
			"only single tracks; web app fires N requests for albums/playlists")
		return
	}
	gw, err := h.openGateway(context.Background(), r)
	if err != nil {
		writeOpenErr(w, err)
		return
	}

	chosen := resolveFormat(req.Format)
	target := transcode.FormatMP3
	if chosen == api.FormatFLAC {
		target = transcode.FormatFLAC
	}

	job, jerr := h.Jobs.New(r.Context(), "deemix", req.URL, string(chosen),
		func(ctx context.Context, j *Job) error {
			if t, terr := gw.GetTrack(ctx, ref.ID); terr == nil && t != nil {
				j.Update(func(s *JobSnapshot) {
					s.Title = t.Title
					s.Artist = t.Artist
					s.Album = t.Album
				})
			}
			mgr := download.NewManager(gw, api.NewPublic(), api.NewMediaService(), download.Options{
				OutputDir:    j.TmpDir(),
				Format:       chosen,
				OutputFormat: target,
				WriteLyrics:  req.Lyrics,
				RealTime:     req.Realtime,
				Log:          h.Log,
				Lyrics:       lyrics.NewLRCLIB(h.Log),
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
			})
			if err := mgr.Track(ctx, ref.ID, nil); err != nil {
				return err
			}
			out := findOnly(j.TmpDir(), "."+string(target))
			if out == "" {
				return fmt.Errorf("encoded file not found")
			}
			j.SetFilePath(out)
			return nil
		})
	if jerr != nil {
		WriteErrFromGo(w, http.StatusInternalServerError, "job_start", jerr)
		return
	}
	writeJobAck(w, job)
}

func (h *DeemixHandlers) openGateway(ctx context.Context, r *http.Request) (*api.Gateway, error) {
	arl, err := arlFromHeader(r)
	if err != nil {
		return nil, err
	}
	gw := api.NewGateway(arl)
	if _, err := gw.Login(ctx); err != nil {
		return nil, httpErr{http.StatusUnauthorized, "deemix_login", err.Error()}
	}
	return gw, nil
}

func writeOpenErr(w http.ResponseWriter, err error) {
	if he, ok := err.(httpErr); ok {
		WriteErr(w, he.code, he.tag, he.msg)
		return
	}
	WriteErrFromGo(w, http.StatusUnauthorized, "deemix_auth", err)
}

type deemixPlaylistReq struct {
	URL      string `json:"url"`
	Format   string `json:"format"`
	Lyrics   bool   `json:"lyrics"`
	Realtime bool   `json:"realtime"`
}

func (h *DeemixHandlers) handlePlaylist(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required")
		return
	}
	var req deemixPlaylistReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_json", err)
		return
	}
	ref, err := deezerurl.Parse(req.URL)
	if err != nil {
		WriteErrFromGo(w, http.StatusBadRequest, "bad_url", err)
		return
	}
	gw, err := h.openGateway(r.Context(), r)
	if err != nil {
		writeOpenErr(w, err)
		return
	}
	chosen := resolveFormat(req.Format)
	target := transcode.FormatMP3
	if chosen == api.FormatFLAC {
		target = transcode.FormatFLAC
	}

	var (
		groupName  string
		groupKind  = string(ref.Kind)
		groupTotal int
		tracks     []*api.Track
	)
	switch ref.Kind {
	case deezerurl.KindPlaylist:
		pl, perr := api.NewPublic().Playlist(r.Context(), ref.ID)
		if perr == nil {
			groupName = pl.Title
		}
		ts, terr := gw.PlaylistTracks(r.Context(), ref.ID)
		if terr != nil {
			WriteErrFromGo(w, http.StatusBadGateway, "deemix_playlist", terr)
			return
		}
		tracks = ts
	case deezerurl.KindAlbum:
		alb, aerr := api.NewPublic().Album(r.Context(), ref.ID)
		if aerr == nil {
			groupName = alb.Title
		}
		ts, terr := gw.AlbumTracks(r.Context(), ref.ID)
		if terr != nil {
			WriteErrFromGo(w, http.StatusBadGateway, "deemix_album", terr)
			return
		}
		tracks = ts
	default:
		WriteErr(w, http.StatusBadRequest, "unsupported_kind",
			"only playlists and albums supported; got "+string(ref.Kind))
		return
	}
	groupTotal = len(tracks)
	if groupTotal == 0 {
		WriteErr(w, http.StatusBadRequest, "empty_playlist", "no tracks in playlist/album")
		return
	}

	arl, _ := arlFromHeader(r)
	type ackJob struct {
		JobID     string `json:"job_id"`
		Title     string `json:"title"`
		EventsURL string `json:"events_url"`
		FileURL   string `json:"file_url"`
		StatusURL string `json:"status_url"`
	}
	out := make([]ackJob, 0, groupTotal)
	for i, t := range tracks {
		title := t.Title
		artist := t.Artist
		album := t.Album
		trackID := t.ID
		idx := i
		runner := func(ctx context.Context, j *Job) error {
			// Each track job opens its own gateway so it can outlive
			// the HTTP request that scheduled it.
			localGW := api.NewGateway(arl)
			if _, lerr := localGW.Login(ctx); lerr != nil {
				return fmt.Errorf("deemix login: %w", lerr)
			}
			j.Update(func(s *JobSnapshot) {
				s.Title = title
				s.Artist = artist
				s.Album = album
			})
			extra := map[string]string{
				"playlist":     groupName,
				"playlist_num": fmt.Sprintf("%03d", idx+1),
				"album_num":    fmt.Sprintf("%02d", idx+1),
			}
			mgr := download.NewManager(localGW, api.NewPublic(), api.NewMediaService(), download.Options{
				OutputDir:    j.TmpDir(),
				Format:       chosen,
				OutputFormat: target,
				WriteLyrics:  req.Lyrics,
				RealTime:     req.Realtime,
				Log:          h.Log,
				Lyrics:       lyrics.NewLRCLIB(h.Log),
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
			})
			if err := mgr.Track(ctx, trackID, extra); err != nil {
				return err
			}
			f := findOnly(j.TmpDir(), "."+string(target))
			if f == "" {
				return fmt.Errorf("encoded file not found")
			}
			j.SetFilePath(f)
			return nil
		}
		trackURL := "https://www.deezer.com/track/" + trackID
		j, jerr := h.Jobs.New(r.Context(), "deemix", trackURL, string(chosen), runner)
		if jerr != nil {
			WriteErrFromGo(w, http.StatusInternalServerError, "job_start", jerr)
			return
		}
		j.Update(func(s *JobSnapshot) {
			s.Title = title
			s.Artist = artist
			s.Album = album
		})
		base := "/api/deemix/jobs/" + j.Snapshot().ID
		out = append(out, ackJob{
			JobID:     j.Snapshot().ID,
			Title:     title,
			EventsURL: base + "/events",
			FileURL:   base + "/file",
			StatusURL: base,
		})
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{
		"playlist": map[string]any{
			"id":    ref.ID,
			"name":  groupName,
			"kind":  groupKind,
			"total": groupTotal,
		},
		"jobs": out,
	})
}

func resolveFormat(s string) api.Format {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "FLAC":
		return api.FormatFLAC
	case "MP3_320", "320":
		return api.FormatMP3_320
	case "MP3_128", "128":
		return api.FormatMP3_128
	case "MP3_64", "64":
		return api.FormatMP3_64
	}
	return api.FormatMP3_320
}
