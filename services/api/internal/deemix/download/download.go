// Package download orchestrates the per-track Deezer pipeline:
//
//	URL → gateway metadata → media-service URL (or legacy crypted URL)
//	→ HTTP stream → Blowfish-CBC stripe decrypt
//	→ transcode.EncodeFromEncoded (remux + tag)
//	→ archive.Add
package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	librespot "github.com/devgianlu/go-librespot"

	"github.com/snehilshah/laya/services/api/internal/archive"
	"github.com/snehilshah/laya/services/api/internal/deemix/api"
	"github.com/snehilshah/laya/services/api/internal/deemix/crypto"
	"github.com/snehilshah/laya/services/api/internal/lyrics"
	"github.com/snehilshah/laya/services/api/internal/transcode"
)

type Options struct {
	OutputDir    string
	Format       api.Format
	OutputFormat transcode.Format // transcode target; defaults to source format
	Archive      *archive.Archive
	SkipExist    bool
	WriteLyrics  bool
	RealTime     bool
	Log          librespot.Logger
	Lyrics       lyrics.Provider
	FFmpegStderr io.Writer
	// OnProgress is invoked from metadata resolution through encode.
	// stage ∈ {"metadata","stream","encode","tag","done"}.
	OnProgress ProgressFn
}

type ProgressFn func(stage string, bytesDone, bytesTotal int64, note string)

type Manager struct {
	gw    *api.Gateway
	media *api.MediaService
	pub   *api.Public
	http  *http.Client
	opts  Options
}

func NewManager(gw *api.Gateway, pub *api.Public, media *api.MediaService, opts Options) *Manager {
	if opts.OutputFormat == "" {
		opts.OutputFormat = mapTargetFormat(opts.Format)
	}
	return &Manager{
		gw:    gw,
		media: media,
		pub:   pub,
		http:  &http.Client{},
		opts:  opts,
	}
}

// mapTargetFormat picks a sensible default container/codec based on
// the requested Deezer source quality. FLAC source → FLAC out; MP3
// sources → MP3 out (remux, no re-encode).
func mapTargetFormat(f api.Format) transcode.Format {
	switch f {
	case api.FormatFLAC:
		return transcode.FormatFLAC
	default:
		return transcode.FormatMP3
	}
}

// Track downloads one track by Deezer ID. extra carries optional
// path-template hints (e.g. playlist_num).
func (m *Manager) Track(ctx context.Context, id string, extra map[string]string) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			m.opts.Log.Errorf("PANIC in Deemix Track(%s): %v\n%s", id, r, debugStack())
			retErr = fmt.Errorf("internal panic downloading %s: %v", id, r)
		}
	}()
	return m.trackInner(ctx, id, extra)
}

func (m *Manager) trackInner(ctx context.Context, id string, extra map[string]string) error {
	t, err := m.gw.GetTrackWithFallback(ctx, id)
	if err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	if t == nil || t.ID == "" {
		return fmt.Errorf("deemix: empty gateway response for track %s", id)
	}

	// Quality fallback ladder. Start at the requested format, walk
	// down. Emit a downgrade warning the first time we drop.
	chosen, url, srcFmt, err := m.resolveStream(ctx, t)
	if err != nil {
		return err
	}
	if chosen != m.opts.Format {
		m.opts.Log.Warnf(
			"deemix: format downgrade requested=%s served=%s for %q "+
				"(filesize=0 or license disallows)",
			m.opts.Format, chosen, t.Title,
		)
	}

	outPath := m.buildPath(t, extra)
	if m.opts.SkipExist {
		if _, err := os.Stat(outPath); err == nil {
			m.opts.Log.Infof("skip %s: already on disk", outPath)
			return nil
		}
	}
	if m.opts.Archive != nil && m.opts.Archive.Has(t.ID) {
		m.opts.Log.Infof("skip %s: in archive", t.Title)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}

	// Pull encrypted stream.
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("deemix: stream status %d for %q", resp.StatusCode, t.Title)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = t.Filesizes[chosen]
	}
	if m.opts.OnProgress != nil {
		m.opts.OnProgress("stream", 0, total, t.Artist+" - "+t.Title)
	}

	// Decrypt the BF_CBC_STRIPE stream (1-of-3 pattern).
	bfKey := crypto.BlowfishKey(t.ID)
	var src io.Reader = crypto.NewStreamReader(resp.Body, bfKey)
	if m.opts.RealTime {
		bitrate := bitrateForFormat(chosen)
		src = transcode.NewRealtimeByteReader(src, bitrate)
	}
	if m.opts.OnProgress != nil {
		src = &byteProgressReader{src: src, total: total, onProgress: m.opts.OnProgress}
	}

	// Optional cover for tagging.
	cover := ""
	if coverURL := api.CoverURL(t.AlbumCoverID); coverURL != "" {
		cp, err := downloadTemp(ctx, m.http, coverURL)
		if err != nil {
			m.opts.Log.Warnf("cover fetch failed: %v", err)
		} else {
			cover = cp
			defer os.Remove(cp)
		}
	}

	tags := transcode.Tags{
		Title:       t.Title,
		Artist:      joinArtists(t.AllArtists),
		AlbumArtist: t.AlbumArtist,
		Album:       t.Album,
		Year:        yearOf(t.ReleaseDate),
		Track:       t.TrackNumber,
		Disc:        t.DiscNumber,
		CoverPath:   cover,
	}
	encOpts := transcode.Options{
		Format:     m.opts.OutputFormat,
		BitrateKb:  bitrateForFormat(chosen),
		Tags:       tags,
		OutPath:    outPath,
		StderrSink: m.opts.FFmpegStderr,
	}

	mode := "fast"
	if m.opts.RealTime {
		mode = "real-time"
	}
	m.opts.Log.Infof("deemix [%s] %s - %s (%s)", mode, tags.Artist, tags.Title, chosen)

	if err := transcode.EncodeFromEncoded(ctx, src, srcFmt, encOpts); err != nil {
		_ = os.Remove(outPath)
		return err
	}
	if m.opts.OnProgress != nil {
		m.opts.OnProgress("encode", total, total, "encoding complete")
	}

	if m.opts.WriteLyrics && m.opts.Lyrics != nil {
		q := lyrics.Query{
			SpotifyTrackID: t.ID, // re-used field; Deezer ID per DeezerProvider
			Title:          t.Title,
			Artist:         firstOr(t.AllArtists, t.Artist),
			Album:          t.Album,
			DurationSec:    t.DurationSec,
		}
		if lyr, err := m.opts.Lyrics.Get(ctx, q); err != nil {
			m.opts.Log.Warnf("lyrics fetch failed: %v", err)
		} else if lyr != nil {
			lrcPath := strings.TrimSuffix(outPath, filepath.Ext(outPath)) + ".lrc"
			if err := lyrics.Write(lrcPath, lyr); err != nil {
				m.opts.Log.Warnf("lyrics write failed: %v", err)
			}
		}
	}

	if m.opts.Archive != nil {
		_ = m.opts.Archive.Add(t.ID, firstOr(t.AllArtists, t.Artist), t.Title, outPath)
	}
	return nil
}

// resolveStream walks the FallbackOrder starting at m.opts.Format,
// returning the first format whose URL we can resolve. Media-service
// (modern) first; legacy crypted URL as fallback.
func (m *Manager) resolveStream(ctx context.Context, t *api.Track) (api.Format, string, transcode.SourceFormat, error) {
	want := m.opts.Format
	if want == "" {
		want = api.FormatMP3_320
	}
	user := m.gw.CurrentUser()
	licenseToken := ""
	if user != nil {
		licenseToken = user.LicenseToken
	}

	found := false
	for _, candidate := range api.FallbackOrder {
		if !qualityAtMostEqual(candidate, want) {
			continue // skip higher tiers than requested
		}
		found = true
		if t.Filesizes[candidate] == 0 {
			continue
		}
		// Premium gating.
		if user != nil {
			if candidate == api.FormatFLAC && !user.CanStreamLossless {
				continue
			}
			if candidate == api.FormatMP3_320 && !user.CanStreamHQ {
				continue
			}
		}
		// Try modern media service first.
		if licenseToken != "" && t.TrackToken != "" {
			if url, err := m.media.ResolveStreamURL(ctx, licenseToken, t.TrackToken, candidate); err == nil {
				return candidate, url, mapSourceFormat(candidate), nil
			} else if !errors.Is(err, api.ErrFormatUnavailable) {
				m.opts.Log.Warnf("media service %s: %v (trying legacy URL)", candidate, err)
			}
		}
		// Legacy fallback.
		if url, err := api.LegacyCryptedURL(t, candidate); err == nil {
			return candidate, url, mapSourceFormat(candidate), nil
		}
	}
	if !found {
		return "", "", "", fmt.Errorf("deemix: requested format %q unknown", want)
	}
	return "", "", "", fmt.Errorf("deemix: no available format for %q (user license %s, all filesizes=0?)", t.Title, userLicenseDesc(user))
}

func qualityAtMostEqual(candidate, want api.Format) bool {
	rank := func(f api.Format) int {
		switch f {
		case api.FormatFLAC:
			return 3
		case api.FormatMP3_320:
			return 2
		case api.FormatMP3_128:
			return 1
		case api.FormatMP3_64:
			return 0
		}
		return -1
	}
	return rank(candidate) <= rank(want)
}

func mapSourceFormat(f api.Format) transcode.SourceFormat {
	switch f {
	case api.FormatFLAC:
		return transcode.SourceFLAC
	default:
		return transcode.SourceMP3
	}
}

func bitrateForFormat(f api.Format) int {
	switch f {
	case api.FormatFLAC:
		return 1000 // ~1 Mbps, used only as a realtime throttle hint
	case api.FormatMP3_320:
		return 320
	case api.FormatMP3_128:
		return 128
	case api.FormatMP3_64:
		return 64
	}
	return 0
}

func userLicenseDesc(u *api.User) string {
	if u == nil {
		return "unauthenticated"
	}
	parts := []string{}
	if u.CanStreamLossless {
		parts = append(parts, "lossless")
	}
	if u.CanStreamHQ {
		parts = append(parts, "hq")
	}
	if len(parts) == 0 {
		return "free"
	}
	return strings.Join(parts, "+")
}

// Album downloads every track of an album.
func (m *Manager) Album(ctx context.Context, id string) error {
	alb, err := m.pub.Album(ctx, id)
	if err != nil {
		return err
	}
	tracks, err := m.gw.AlbumTracks(ctx, id)
	if err != nil {
		return err
	}
	m.opts.Log.Infof("album %s: %d tracks", alb.Title, len(tracks))
	for i, t := range tracks {
		extra := map[string]string{
			"album_num": fmt.Sprintf("%02d", i+1),
			"album":     alb.Title,
		}
		if err := m.Track(ctx, t.ID, extra); err != nil {
			m.opts.Log.Errorf("track %s failed: %v", t.Title, err)
		}
	}
	return nil
}

// Playlist downloads every track in a playlist.
func (m *Manager) Playlist(ctx context.Context, id string) error {
	pl, err := m.pub.Playlist(ctx, id)
	if err != nil {
		return err
	}
	tracks, err := m.gw.PlaylistTracks(ctx, id)
	if err != nil {
		return err
	}
	m.opts.Log.Infof("playlist %s: %d tracks", pl.Title, len(tracks))
	for i, t := range tracks {
		extra := map[string]string{
			"playlist":     pl.Title,
			"playlist_num": fmt.Sprintf("%03d", i+1),
		}
		if err := m.Track(ctx, t.ID, extra); err != nil {
			m.opts.Log.Errorf("track %s failed: %v", t.Title, err)
		}
	}
	return nil
}

func (m *Manager) buildPath(t *api.Track, extra map[string]string) string {
	ext := m.opts.OutputFormat.Ext()
	var rel string
	switch {
	case extra["playlist"] != "":
		rel = filepath.Join(
			sanitize(extra["playlist"]),
			fmt.Sprintf("%s - %s - %s.%s",
				orDash(extra["playlist_num"]),
				sanitize(firstOr(t.AllArtists, t.Artist)),
				sanitize(t.Title),
				ext,
			),
		)
	default:
		rel = filepath.Join(
			sanitize(firstOr(t.AllArtists, t.Artist)),
			sanitize(t.Album),
			fmt.Sprintf("%s - %s.%s",
				orDash(extra["album_num"]),
				sanitize(t.Title),
				ext,
			),
		)
	}
	return filepath.Join(m.opts.OutputDir, rel)
}

func orDash(s string) string {
	if s == "" {
		return "00"
	}
	return s
}

var sanitizeRe = regexp.MustCompile(`[/\\:*?"<>|\x00-\x1f]`)

func sanitize(s string) string {
	s = sanitizeRe.ReplaceAllString(s, "_")
	s = strings.TrimSpace(s)
	if s == "" {
		s = "_"
	}
	return s
}

func joinArtists(a []string) string {
	if len(a) == 0 {
		return "Unknown"
	}
	return strings.Join(a, ", ")
}

func firstOr(a []string, fallback string) string {
	if len(a) > 0 {
		return a[0]
	}
	return fallback
}

func yearOf(d string) string {
	if len(d) >= 4 {
		return d[:4]
	}
	return ""
}

func downloadTemp(ctx context.Context, c *http.Client, url string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("cover http %d", resp.StatusCode)
	}
	f, err := os.CreateTemp("", "deemix-cover-*.jpg")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	f.Close()
	return f.Name(), nil
}

func debugStack() string {
	buf := make([]byte, 64<<10)
	n := runtime.Stack(buf, false)
	return string(buf[:n])
}

// byteProgressReader counts decrypted bytes and emits at most one
// progress event per 100ms. Non-fatal: stream still proceeds even if
// the reporter callback panics.
type byteProgressReader struct {
	src        io.Reader
	total      int64
	done       int64
	last       time.Time
	onProgress ProgressFn
}

func (r *byteProgressReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 {
		r.done += int64(n)
		if now := time.Now(); now.Sub(r.last) >= 100*time.Millisecond {
			r.last = now
			r.onProgress("stream", r.done, r.total, "")
		}
	}
	return n, err
}
