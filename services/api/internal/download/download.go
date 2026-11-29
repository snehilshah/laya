// Package download orchestrates the per-track pipeline:
// metadata → librespot stream → ffmpeg encode → tag → archive.
package download

import (
	"context"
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
	"github.com/devgianlu/go-librespot/player"
	"github.com/devgianlu/go-librespot/session"

	"github.com/snehilshah/laya/services/api/internal/archive"
	"github.com/snehilshah/laya/services/api/internal/lyrics"
	"github.com/snehilshah/laya/services/api/internal/transcode"
	"github.com/snehilshah/laya/services/api/internal/webapi"
)

type Options struct {
	OutputDir   string
	Format      transcode.Format
	BitrateKb   int
	Archive     *archive.Archive
	SkipExist   bool
	WriteLyrics bool
	RealTime    bool
	Log         librespot.Logger
	// Lyrics is the provider chain (Spotify → LRCLIB → cache). When
	// WriteLyrics is true and Lyrics is nil, the download proceeds
	// without lyrics — never fatal.
	Lyrics lyrics.Provider
	// FFmpegStderr, if set, gets ffmpeg's stderr appended. Use a log
	// file in TUI mode so ffmpeg messages don't corrupt the screen.
	FFmpegStderr io.Writer
	// OnProgress, if set, gets called for each meta event (title,
	// stage transitions) AND for each PCM read so HTTP clients can
	// render a progress bar. byteCount is cumulative encoded-source
	// bytes (PCM byte count for Spotify); total is the projected
	// final byte count (computed from track duration). Either may be
	// zero in early stages.
	OnProgress ProgressFn
}

// ProgressFn matches serve.Progress without importing the serve pkg.
// stage ∈ {"queued","metadata","stream","encode","tag","done"}.
type ProgressFn func(stage string, bytesDone, bytesTotal int64, note string)

// pcmProgressReader counts float32 samples * 4 bytes and emits a
// progress event no more than once per 100ms to avoid flooding SSE.
type pcmProgressReader struct {
	src        transcode.PCMReader
	total      int64
	done       int64
	last       time.Time
	onProgress ProgressFn
}

func wrapPCMProgress(src transcode.PCMReader, total int64, on ProgressFn) transcode.PCMReader {
	return &pcmProgressReader{src: src, total: total, onProgress: on}
}

func (r *pcmProgressReader) Read(p []float32) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 {
		r.done += int64(n) * 4
		if now := time.Now(); now.Sub(r.last) >= 100*time.Millisecond {
			r.last = now
			r.onProgress("stream", r.done, r.total, "")
		}
	}
	return n, err
}

type Manager struct {
	api    *webapi.Client
	player *player.Player
	http   *http.Client
	sess   *session.Session
	opts   Options
}

func NewManager(sess *session.Session, api *webapi.Client, p *player.Player, opts Options) *Manager {
	// One-time bitrate rounding notice. Spotify only ships 96/160/320
	// kbps Vorbis variants; anything else is rounded by bitrateFor.
	if opts.BitrateKb > 0 && opts.Format != transcode.FormatFLAC {
		rounded := bitrateFor(opts.BitrateKb)
		if rounded != opts.BitrateKb {
			opts.Log.Warnf(
				"requested %d kbps is not a Spotify-native rate; rounding to %d kbps for source selection "+
					"(re-encoded output bitrate is still %d kbps)",
				opts.BitrateKb, rounded, opts.BitrateKb,
			)
		}
	}
	return &Manager{
		api:    api,
		player: p,
		http:   &http.Client{},
		sess:   sess,
		opts:   opts,
	}
}

// Track downloads a single track by Spotify base62 ID. extra holds
// optional placeholders for playlist context (e.g. playlist name,
// track index).
func (m *Manager) Track(ctx context.Context, id string, extra map[string]string) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			m.opts.Log.Errorf("PANIC in Track(%s): %v\n%s", id, r, debugStack())
			retErr = fmt.Errorf("internal panic downloading %s: %v", id, r)
		}
	}()
	return m.trackInner(ctx, id, extra)
}

func (m *Manager) trackInner(ctx context.Context, id string, extra map[string]string) error {
	t, err := m.api.Track(ctx, id)
	if err != nil {
		return fmt.Errorf("metadata: %w", err)
	}
	if !t.IsPlayable {
		m.opts.Log.Warnf("skip %s: not playable", t.Name)
		return nil
	}

	outPath := m.buildPath(t, extra)
	if m.opts.SkipExist {
		if _, err := os.Stat(outPath); err == nil {
			m.opts.Log.Infof("skip %s: already on disk", outPath)
			return nil
		}
	}
	if m.opts.Archive != nil && m.opts.Archive.Has(t.ID) {
		m.opts.Log.Infof("skip %s: in archive", t.Name)
		return nil
	}

	spotID, err := librespot.SpotifyIdFromBase62(librespot.SpotifyIdTypeTrack, t.ID)
	if err != nil {
		return err
	}

	requestedBR := bitrateFor(m.opts.BitrateKb)
	stream, err := m.player.NewStream(ctx, m.http, *spotID, requestedBR, 0)
	if err != nil {
		return fmt.Errorf("open stream: %w", err)
	}

	m.warnOnDowngrade(t, stream, requestedBR)

	// Hard-fail when the user asked for FLAC and Spotify silently
	// returned a lossy stream. Without this we'd happily re-encode
	// lossy Vorbis PCM into a .flac container, producing a misleading
	// "lossless" file. FLAC playback requires Spotify Hi-Fi /
	// Platinum at the time of writing.
	if m.opts.Format == transcode.FormatFLAC && stream != nil && stream.File != nil && stream.File.Format != nil {
		got := player.GetAudioFileFormatAudioFormat(*stream.File.Format)
		if got != player.AudioFormatFLAC {
			return fmt.Errorf(
				"FLAC requested but Spotify returned %s for %q. "+
					"FLAC source requires a Spotify Hi-Fi/Platinum account; "+
					"pick OGG/MP3/M4A/Opus or upgrade your subscription",
				audioFormatName(got), t.Name,
			)
		}
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}

	cover := ""
	if url := bestCoverURL(t.Album.Images); url != "" {
		cover, err = downloadTemp(ctx, m.http, url)
		if err != nil {
			m.opts.Log.Warnf("cover fetch failed: %v", err)
		} else {
			defer os.Remove(cover)
		}
	}

	tags := transcode.Tags{
		Title:       t.Name,
		Artist:      joinArtists(t.Artists),
		AlbumArtist: firstArtist(t.Artists),
		Album:       t.Album.Name,
		Year:        yearOf(t.Album.ReleaseDate),
		Track:       t.TrackNumber,
		Disc:        t.DiscNumber,
		CoverPath:   cover,
	}

	encOpts := transcode.Options{
		Format:     m.opts.Format,
		BitrateKb:  m.opts.BitrateKb,
		Tags:       tags,
		OutPath:    outPath,
		StderrSink: m.opts.FFmpegStderr,
	}

	mode := "fast"
	if m.opts.RealTime {
		mode = "real-time"
	}
	m.opts.Log.Infof("downloading [%s] %s - %s", mode, tags.Artist, tags.Title)

	// Project a byte total so the UI can render a percentage.
	// PCM = 44100 Hz * 2 channels * 4 bytes (float32) per sample.
	const pcmBytesPerSec int64 = 44100 * 2 * 4
	pcmTotal := int64(t.DurationMs) * pcmBytesPerSec / 1000

	if m.opts.OnProgress != nil {
		m.opts.OnProgress("stream", 0, pcmTotal, tags.Artist+" - "+tags.Title)
	}

	var src transcode.PCMReader = stream.Source
	if m.opts.RealTime {
		src = transcode.NewRealtimeReader(stream.Source)
	}
	if m.opts.OnProgress != nil {
		src = wrapPCMProgress(src, pcmTotal, m.opts.OnProgress)
	}
	if err := transcode.EncodeFromPCM(ctx, src, encOpts); err != nil {
		_ = os.Remove(outPath)
		return err
	}
	if m.opts.OnProgress != nil {
		m.opts.OnProgress("encode", pcmTotal, pcmTotal, "encoding complete")
	}

	if m.opts.WriteLyrics && m.opts.Lyrics != nil {
		q := lyrics.Query{
			SpotifyTrackID: t.ID,
			Title:          t.Name,
			Artist:         firstArtist(t.Artists),
			Album:          t.Album.Name,
			DurationSec:    t.DurationMs / 1000,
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
		_ = m.opts.Archive.Add(t.ID, firstArtist(t.Artists), t.Name, outPath)
	}
	return nil
}

// Album downloads every track of an album.
func (m *Manager) Album(ctx context.Context, id string) error {
	alb, tracks, err := m.api.AlbumWithTracks(ctx, id)
	if err != nil {
		return err
	}
	m.opts.Log.Infof("album %s: %d tracks", alb.Name, len(tracks))
	for i, t := range tracks {
		extra := map[string]string{
			"album_num": fmt.Sprintf("%02d", i+1),
		}
		if err := m.Track(ctx, t.ID, extra); err != nil {
			m.opts.Log.Errorf("track %s failed: %v", t.Name, err)
		}
	}
	return nil
}

// Playlist downloads every track in a playlist.
func (m *Manager) Playlist(ctx context.Context, id string) error {
	pl, tracks, err := m.api.Playlist(ctx, id)
	if err != nil {
		return err
	}
	m.opts.Log.Infof("playlist %s: %d tracks", pl.Name, len(tracks))
	for i, t := range tracks {
		extra := map[string]string{
			"playlist":     pl.Name,
			"playlist_num": fmt.Sprintf("%03d", i+1),
		}
		if err := m.Track(ctx, t.ID, extra); err != nil {
			m.opts.Log.Errorf("track %s failed: %v", t.Name, err)
		}
	}
	return nil
}

// Artist downloads every track of every album by the artist.
func (m *Manager) Artist(ctx context.Context, id string) error {
	albums, err := m.api.ArtistAlbums(ctx, id)
	if err != nil {
		return err
	}
	for _, a := range albums {
		if err := m.Album(ctx, a.ID); err != nil {
			m.opts.Log.Errorf("album %s failed: %v", a.Name, err)
		}
	}
	return nil
}

// Liked downloads the user's "Liked Songs".
func (m *Manager) Liked(ctx context.Context) error {
	tracks, err := m.api.Liked(ctx)
	if err != nil {
		return err
	}
	m.opts.Log.Infof("liked songs: %d tracks", len(tracks))
	for _, t := range tracks {
		extra := map[string]string{"playlist": "Liked Songs"}
		if err := m.Track(ctx, t.ID, extra); err != nil {
			m.opts.Log.Errorf("track %s failed: %v", t.Name, err)
		}
	}
	return nil
}

// Followed downloads everything by every followed artist.
func (m *Manager) Followed(ctx context.Context) error {
	artists, err := m.api.Followed(ctx)
	if err != nil {
		return err
	}
	for _, a := range artists {
		if err := m.Artist(ctx, a.ID); err != nil {
			m.opts.Log.Errorf("artist %s failed: %v", a.Name, err)
		}
	}
	return nil
}

// warnOnDowngrade compares what the user asked for against what
// Spotify actually served. Spotify silently swaps formats and
// bitrates when the account tier or region doesn't allow the
// requested variant; we surface those swaps so the user knows.
func (m *Manager) warnOnDowngrade(t *webapi.Track, stream *player.Stream, requestedKb int) {
	if stream == nil || stream.File == nil || stream.File.Format == nil {
		return
	}
	gotFormat := player.GetAudioFileFormatAudioFormat(*stream.File.Format)
	gotKb := player.GetFormatBitrate(*stream.File.Format)

	// Format downgrade: e.g. asked FLAC, got Vorbis.
	wantFormat := wantedAudioFormat(m.opts.Format)
	if wantFormat != player.AudioFormatUnknown && gotFormat != wantFormat {
		m.opts.Log.Warnf(
			"format downgrade: requested %s, server returned %s for %q "+
				"(track likely not available in that format on this account/region)",
			audioFormatName(wantFormat), audioFormatName(gotFormat), t.Name,
		)
	}

	// Bitrate downgrade: only meaningful for Vorbis (the bitrate
	// enum is 96/160/320). For FLAC the bitrate field is 0.
	if gotKb > 0 && gotKb < requestedKb {
		m.opts.Log.Warnf(
			"bitrate downgrade: requested %d kbps, server returned %d kbps for %q "+
				"(free accounts cap at 160 kbps; upgrade to Premium for 320 kbps)",
			requestedKb, gotKb, t.Name,
		)
	}
}

// wantedAudioFormat maps our transcode.Format to the librespot
// AudioFormat we want to ingest. For lossy targets we don't care
// which lossy source Spotify hands us (we re-encode anyway), so we
// only enforce FLAC.
func wantedAudioFormat(f transcode.Format) player.AudioFormat {
	if f == transcode.FormatFLAC {
		return player.AudioFormatFLAC
	}
	return player.AudioFormatUnknown
}

func audioFormatName(f player.AudioFormat) string {
	switch f {
	case player.AudioFormatFLAC:
		return "FLAC"
	case player.AudioFormatOGGVorbis:
		return "OGG Vorbis"
	case player.AudioFormatMP3:
		return "MP3"
	case player.AudioFormatAAC:
		return "AAC"
	default:
		return "unknown"
	}
}

func debugStack() string {
	const size = 64 << 10
	buf := make([]byte, size)
	n := runtime.Stack(buf, false)
	return string(buf[:n])
}

func (m *Manager) buildPath(t *webapi.Track, extra map[string]string) string {
	ext := m.opts.Format.Ext()
	var rel string
	switch {
	case extra["playlist"] != "":
		num := extra["playlist_num"]
		rel = filepath.Join(
			sanitize(extra["playlist"]),
			fmt.Sprintf("%s - %s - %s.%s",
				orDash(num), sanitize(firstArtist(t.Artists)), sanitize(t.Name), ext),
		)
	default:
		rel = filepath.Join(
			sanitize(firstArtist(t.Artists)),
			sanitize(t.Album.Name),
			fmt.Sprintf("%s - %s.%s",
				orDash(extra["album_num"]), sanitize(t.Name), ext),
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

func joinArtists(a []webapi.Artist) string {
	names := make([]string, 0, len(a))
	for _, x := range a {
		names = append(names, x.Name)
	}
	return strings.Join(names, ", ")
}

func firstArtist(a []webapi.Artist) string {
	if len(a) == 0 {
		return "Unknown"
	}
	return a[0].Name
}

func yearOf(date string) string {
	if len(date) >= 4 {
		return date[:4]
	}
	return ""
}

func bestCoverURL(imgs []webapi.Image) string {
	best := ""
	bestW := 0
	for _, i := range imgs {
		if i.Width > bestW {
			bestW = i.Width
			best = i.URL
		}
	}
	return best
}

func bitrateFor(kb int) int {
	// go-librespot accepts 96, 160, 320 for vorbis. Round to nearest.
	switch {
	case kb >= 280:
		return 320
	case kb >= 130:
		return 160
	case kb > 0:
		return 96
	default:
		return 320
	}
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
	f, err := os.CreateTemp("", "zotify-cover-*.jpg")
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
