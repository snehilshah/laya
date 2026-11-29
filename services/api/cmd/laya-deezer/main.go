// Command laya-deezer downloads tracks, albums, and playlists from Deezer
// via an ARL cookie.
package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/snehilshah/laya/services/api/internal/archive"
	"github.com/snehilshah/laya/services/api/internal/config"
	"github.com/snehilshah/laya/services/api/internal/deemix/api"
	"github.com/snehilshah/laya/services/api/internal/deemix/creds"
	"github.com/snehilshah/laya/services/api/internal/deemix/deezerurl"
	"github.com/snehilshah/laya/services/api/internal/deemix/download"
	"github.com/snehilshah/laya/services/api/internal/logx"
	"github.com/snehilshah/laya/services/api/internal/lyrics"
	"github.com/snehilshah/laya/services/api/internal/transcode"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		if err := runServe(); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	out := flag.String("out", "", "output directory")
	format := flag.String("format", "", "quality: flac | mp3_320 | mp3_128 | mp3_64 (default: flac)")
	withLyrics := flag.Bool("lyrics", false, "save .lrc lyrics next to each track (Deezer native → LRCLIB fallback)")
	lyricsSource := flag.String("lyrics-source", "", "lyrics provider order: deezer_first (default) | lrclib_only | deezer_only")
	realTime := flag.Bool("real-time", false, "throttle downloads to playback bitrate (anti-ban)")
	skipExist := flag.Bool("skip-existing", true, "skip if output file already exists")
	skipArchive := flag.Bool("skip-archive", false, "skip if track is in archive (download history)")
	arlFlag := flag.String("arl", "", "Deezer ARL cookie (or set LAYA_ARL, or it will be loaded from arl.json)")
	logoutFlag := flag.Bool("logout", false, "delete saved ARL and exit")
	logLevel := flag.String("log", "info", "log level: error | warn | info | debug")
	cfgPath := flag.String("config", "", "path to config.yml (default: <user-config-dir>/laya/config.yml)")
	flag.Usage = usage
	flag.Parse()

	cfg := loadConfig(*cfgPath)

	credsPath, err := creds.DefaultPath()
	if err != nil {
		return err
	}
	if *logoutFlag {
		if err := creds.Wipe(credsPath); err != nil {
			return err
		}
		fmt.Println("logged out:", credsPath)
		return nil
	}

	arl := resolveARL(*arlFlag, credsPath)
	if arl == "" {
		return fmt.Errorf("no ARL provided. Pass -arl, set LAYA_ARL, or write %s. "+
			"See README for how to grab the ARL cookie from your browser.", credsPath)
	}
	// Persist a freshly-provided ARL for next run.
	if *arlFlag != "" {
		if err := creds.Save(credsPath, arl); err != nil {
			fmt.Fprintln(os.Stderr, "warn: could not persist ARL:", err)
		}
	}

	logFile, logPath, err := logx.OpenLogFileFor(appdir.Name)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logFile.Close()
	log := logx.NewWithWriter(parseLevel(*logLevel), io.MultiWriter(os.Stderr, logFile))
	log.Infof("logging to %s", logPath)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	gw := api.NewGateway(arl)
	user, err := gw.Login(ctx)
	if err != nil {
		return fmt.Errorf("deezer login: %w", err)
	}
	log.Infof("logged in as %s (country=%s license=lossless:%v hq:%v)",
		user.Name, user.Country, user.CanStreamLossless, user.CanStreamHQ)

	media := api.NewMediaService()
	pub := api.NewPublic()

	chosenFmt := resolveFormat(*format, cfg.Format)
	if chosenFmt == api.FormatFLAC && !user.CanStreamLossless {
		log.Warnf("FLAC requested but ARL not Hi-Fi licensed — will downgrade to MP3_320")
	}
	if chosenFmt == api.FormatMP3_320 && !user.CanStreamHQ {
		log.Warnf("MP3_320 requested but ARL not HQ licensed — will downgrade to MP3_128")
	}

	outputDir := *out
	if outputDir == "" {
		if cfg.Output != "" {
			outputDir = cfg.Output
		} else {
			outputDir = defaultOut()
		}
	}

	rt := *realTime
	if !rt && cfg.RealTime != nil {
		rt = *cfg.RealTime
	}
	withLyr := *withLyrics
	if !withLyr && cfg.Lyrics != nil {
		withLyr = *cfg.Lyrics
	}
	skipEx := *skipExist
	if cfg.SkipExisting != nil {
		skipEx = *cfg.SkipExisting
	}
	skipArch := *skipArchive
	if !skipArch && cfg.SkipArchive != nil {
		skipArch = *cfg.SkipArchive
	}

	var arch *archive.Archive
	if !skipArch {
		arch, err = openArchive()
		if err != nil {
			return err
		}
	}

	lyrChain, err := buildLyricsChain(gw, log, *lyricsSource, cfg.LyricsCacheDir, cfg.LyricsCacheMax)
	if err != nil {
		return fmt.Errorf("lyrics chain: %w", err)
	}

	opts := download.Options{
		OutputDir:    outputDir,
		Format:       chosenFmt,
		Archive:      arch,
		SkipExist:    skipEx,
		WriteLyrics:  withLyr,
		RealTime:     rt,
		Log:          log,
		Lyrics:       lyrChain,
		FFmpegStderr: logFile,
	}
	if err := transcode.CheckEncoder(opts.OutputFormat); err != nil && opts.OutputFormat != "" {
		log.Warnf("encoder check %s: %v (will rely on remux for matching codecs)", opts.OutputFormat, err)
	}

	mgr := download.NewManager(gw, pub, media, opts)

	args := flag.Args()
	if len(args) == 0 {
		return fmt.Errorf("no URL given. Try: laya-deezer https://www.deezer.com/track/3135556")
	}
	for _, arg := range args {
		if err := dispatch(ctx, mgr, arg); err != nil {
			log.Errorf("%s: %v", arg, err)
		}
	}
	return nil
}

func dispatch(ctx context.Context, m *download.Manager, arg string) error {
	ref, err := deezerurl.Parse(arg)
	if err != nil {
		return err
	}
	switch ref.Kind {
	case deezerurl.KindTrack:
		return m.Track(ctx, ref.ID, nil)
	case deezerurl.KindAlbum:
		return m.Album(ctx, ref.ID)
	case deezerurl.KindPlaylist:
		return m.Playlist(ctx, ref.ID)
	case deezerurl.KindArtist:
		return fmt.Errorf("artist downloads not yet supported in laya-deezer (use individual album URLs)")
	}
	return fmt.Errorf("unsupported kind: %s", ref.Kind)
}

func resolveARL(fromFlag, credsPath string) string {
	if fromFlag != "" {
		return fromFlag
	}
	if v := appdir.Getenv("ARL"); v != "" {
		return v
	}
	c, err := creds.Load(credsPath)
	if err == nil && c.ARL != "" {
		return c.ARL
	}
	return ""
}

func resolveFormat(fromFlag, fromCfg string) api.Format {
	v := strings.ToUpper(strings.TrimSpace(fromFlag))
	if v == "" {
		v = strings.ToUpper(strings.TrimSpace(fromCfg))
	}
	switch v {
	case "FLAC":
		return api.FormatFLAC
	case "MP3_320", "MP3-320", "320":
		return api.FormatMP3_320
	case "MP3_128", "MP3-128", "128":
		return api.FormatMP3_128
	case "MP3_64", "MP3-64", "64":
		return api.FormatMP3_64
	default:
		return api.FormatFLAC
	}
}

func buildLyricsChain(gw *api.Gateway, log *logx.Logger, source, cacheDir string, cacheMax int) (lyrics.Provider, error) {
	if cacheDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		cacheDir = filepath.Join(base, appdir.Name, "lyrics-cache")
	}
	cache, err := lyrics.NewCache(cacheDir, cacheMax)
	if err != nil {
		return nil, err
	}
	dz := &lyrics.DeezerProvider{
		Source:   &deezerLyricsAdapter{gw: gw},
		DeezerID: func(q lyrics.Query) string { return q.SpotifyTrackID },
	}
	cached := &lyrics.CachedProvider{Inner: lyrics.NewLRCLIB(log), Cache: cache}
	var steps []lyrics.Step
	switch source {
	case "lrclib_only":
		steps = []lyrics.Step{{Name: "lrclib", Provider: cached}}
	case "deezer_only":
		steps = []lyrics.Step{{Name: "deezer", Provider: dz}}
	default:
		steps = []lyrics.Step{
			{Name: "deezer", Provider: dz},
			{Name: "lrclib", Provider: cached},
		}
	}
	return &lyrics.Chain{Steps: steps, Log: log}, nil
}

type deezerLyricsAdapter struct{ gw *api.Gateway }

func (a *deezerLyricsAdapter) Lyrics(ctx context.Context, trackID string) ([]lyrics.DeezerLine, error) {
	lines, err := a.gw.Lyrics(ctx, trackID)
	if err != nil {
		return nil, err
	}
	out := make([]lyrics.DeezerLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, lyrics.DeezerLine{StartTimeMs: l.StartTimeMs, Words: l.Words, Synced: l.Synced})
	}
	return out, nil
}

func loadConfig(path string) *config.Config {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return &config.Config{}
		}
		path = filepath.Join(dir, appdir.Name, "config.yml")
	}
	c, err := config.Load(path)
	if err != nil {
		return &config.Config{}
	}
	return c
}

func openArchive() (*archive.Archive, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return archive.Open(filepath.Join(dir, appdir.Name, "archive.tsv"))
}

func defaultOut() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "./Music"
	}
	return filepath.Join(home, "Music", appdir.DisplayName)
}

func parseLevel(s string) logx.Level {
	switch strings.ToLower(s) {
	case "error":
		return logx.LevelError
	case "warn":
		return logx.LevelWarn
	case "debug":
		return logx.LevelDebug
	default:
		return logx.LevelInfo
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `laya-deezer - download from Deezer via ARL (part of Laya)

USAGE
  laya-deezer [flags] <deezer-url-or-uri> ...
  laya-deezer -logout

EXAMPLES
  laya-deezer https://www.deezer.com/track/3135556
  laya-deezer -format mp3_320 deezer:album:302127

ARL
  laya-deezer authenticates with a long-lived Deezer session cookie called
  ARL. Grab it from your browser:
    1. Sign in at https://www.deezer.com.
    2. Open DevTools → Application → Cookies → www.deezer.com.
    3. Copy the 192-char hex value of the "arl" cookie.
  Pass it with -arl, set LAYA_ARL, or save to ~/.config/laya/arl.json.

FLAGS
`)
	flag.PrintDefaults()
}
