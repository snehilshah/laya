// Command laya-spotify downloads tracks, albums, playlists, liked songs,
// and followed artists from Spotify.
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

	"github.com/devgianlu/go-librespot/player"
	"github.com/devgianlu/go-librespot/session"

	"github.com/snehilshah/laya/services/api/internal/archive"
	"github.com/snehilshah/laya/services/api/internal/auth"
	"github.com/snehilshah/laya/services/api/internal/config"
	"github.com/snehilshah/laya/services/api/internal/creds"
	"github.com/snehilshah/laya/services/api/internal/download"
	"github.com/snehilshah/laya/services/api/internal/logx"
	"github.com/snehilshah/laya/services/api/internal/lyrics"
	"github.com/snehilshah/laya/services/api/internal/spotifyurl"
	"github.com/snehilshah/laya/services/api/internal/transcode"
	"github.com/snehilshah/laya/services/api/internal/tui"
	"github.com/snehilshah/laya/services/api/internal/webapi"
	"github.com/snehilshah/laya/services/api/internal/webauth"
)

func main() {
	// Intercept the `serve` subcommand before stdlib flag parsing —
	// stdlib `flag` is single-command, so we hard-fork on args[1].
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

type flags struct {
	output       string
	format       string
	bitrate      int
	skipExist    bool
	skipArchive  bool
	withLyrics   bool
	lyricsSource string
	logout       bool
	liked        bool
	followed     bool
	realTime     bool
	logLevel     string
	callbackPort int
	clientID     string
	configPath   string
	writeConfig  bool
}

func run() error {
	// First pass: parse just the -config flag so we can load the file
	// and use its values as defaults for the rest. CLI flags then
	// override.
	cfgPathFlag := flag.String("config", "", "path to config.yml (default: <user-config-dir>/laya/config.yml)")
	writeCfg := flag.Bool("write-config", false, "write a commented example config to the default path and exit")
	// declare other flags but parse below after we know defaults
	var f flags
	flag.StringVar(&f.format, "format", "", "audio format: ogg | mp3 | m4a | opus | flac")
	flag.IntVar(&f.bitrate, "bitrate", 0, "target bitrate kbps (96/160/320; ignored for flac)")
	flag.StringVar(&f.output, "out", "", "output directory")
	flag.BoolVar(&f.skipExist, "skip-existing", true, "skip if the output file already exists")
	flag.BoolVar(&f.skipArchive, "skip-archive", false, "skip if track is in archive (download history)")
	flag.BoolVar(&f.withLyrics, "lyrics", false, "also save synced .lrc next to each track")
	flag.StringVar(&f.lyricsSource, "lyrics-source", "", "lyrics provider order: spotify_first (default) | lrclib_only | spotify_only")
	flag.BoolVar(&f.logout, "logout", false, "delete saved credentials and exit")
	flag.BoolVar(&f.liked, "liked", false, "download Liked Songs")
	flag.BoolVar(&f.followed, "followed", false, "download all albums by every followed artist")
	flag.BoolVar(&f.realTime, "real-time", false, "throttle downloads to playback speed (slower, but looks like a normal client to Spotify — reduces rate-limit / ban risk)")
	flag.StringVar(&f.logLevel, "log", "", "log level: error | warn | info | debug")
	flag.IntVar(&f.callbackPort, "callback-port", 0, "OAuth redirect port for the streaming login (0 = random free port)")
	flag.StringVar(&f.clientID, "client-id", "", "Spotify Developer App Client ID (or set LAYA_CLIENT_ID). See README on how to create one.")
	flag.Usage = usage
	flag.Parse()
	f.configPath = *cfgPathFlag
	f.writeConfig = *writeCfg

	if f.writeConfig {
		path := f.configPath
		if path == "" {
			p, err := config.DefaultPath()
			if err != nil {
				return err
			}
			path = p
		}
		if err := config.WriteExample(path); err != nil {
			return err
		}
		fmt.Println("wrote example config:", path)
		return nil
	}

	cfgPath := f.configPath
	if cfgPath == "" {
		p, _ := config.DefaultPath()
		cfgPath = p
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}

	// Merge: config provides defaults; CLI flags override when set.
	if f.output == "" {
		if cfg.Output != "" {
			f.output = cfg.Output
		} else {
			f.output = defaultOut()
		}
	}
	if f.format == "" {
		if cfg.Format != "" {
			f.format = cfg.Format
		} else {
			f.format = "ogg"
		}
	}
	if f.bitrate == 0 {
		if cfg.Bitrate > 0 {
			f.bitrate = cfg.Bitrate
		} else {
			f.bitrate = 320
		}
	}
	if f.logLevel == "" {
		if cfg.LogLevel != "" {
			f.logLevel = cfg.LogLevel
		} else {
			f.logLevel = "info"
		}
	}
	// Bools: respect config when present, unless user explicitly
	// passed the flag. We can't tell from `flag` if a default was
	// taken vs explicit, so config silently overrides only when CLI
	// matches our zero-value (false) AND config has a value set.
	// Real-time / lyrics / skip-existing / skip-archive:
	if !f.realTime {
		f.realTime = config.Bool(cfg.RealTime, false)
	}
	if !f.withLyrics {
		f.withLyrics = config.Bool(cfg.Lyrics, false)
	}
	// skipExist defaults to true; only override from config if user
	// hasn't passed it. We approximate "user didn't pass it" by
	// keeping the flag default at true and letting config flip it.
	if cfg.SkipExisting != nil {
		f.skipExist = *cfg.SkipExisting
	}
	if !f.skipArchive {
		f.skipArchive = config.Bool(cfg.SkipArchive, false)
	}
	if f.clientID == "" && cfg.ClientID != "" {
		f.clientID = cfg.ClientID
	}

	credsPath, err := creds.DefaultPath()
	if err != nil {
		return err
	}

	if f.logout {
		if err := creds.Wipe(credsPath); err != nil {
			return err
		}
		if p, perr := webauth.DefaultCachePath(); perr == nil {
			_ = os.Remove(p)
		}
		fmt.Println("logged out:", credsPath)
		return nil
	}

	args := flag.Args()
	tuiMode := len(args) == 0 && !f.liked && !f.followed

	// In TUI mode we route logs to a file. Writing to stderr while
	// Bubble Tea owns the alternate screen scrambles the rendering and
	// can hide panics. The log file path is printed at startup so the
	// user can `tail -f` it.
	logFile, logPath, err := logx.OpenLogFile()
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logFile.Close()

	var log *logx.Logger
	if tuiMode {
		log = logx.NewWithWriter(parseLevel(f.logLevel), logFile)
		fmt.Fprintf(os.Stderr, "laya: logging to %s (tail -f to watch live)\n", logPath)
	} else {
		// Plain CLI: write to both stderr and the log file.
		log = logx.NewWithWriter(parseLevel(f.logLevel), io.MultiWriter(os.Stderr, logFile))
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	log.Infof("authenticating (creds: %s)", credsPath)
	sess, err := auth.Login(ctx, auth.Options{
		Log:          log,
		CredsPath:    credsPath,
		CallbackPort: f.callbackPort,
	})
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	defer sess.Close()
	log.Infof("logged in as %s", sess.Username())

	webTokenCache, err := webauth.DefaultCachePath()
	if err != nil {
		return err
	}
	var ts webapi.TokenSource
	if id := resolveClientID(f.clientID); id != "" {
		wauth, err := webauth.New(webauth.Options{ClientID: id, CachePath: webTokenCache})
		if err != nil {
			return err
		}
		ts = wauth
	} else {
		log.Warnf("no Spotify Developer client ID set; using the shared librespot token for Web API calls (may hit 429s). Set LAYA_CLIENT_ID or -client-id for a private quota.")
	}
	api := webapi.New(sess, ts, log)

	// Country code is required by player.NewStream to evaluate
	// region-restricted media. Fetch from /v1/me; fall back to US so
	// downloads still work even if the profile call fails.
	country := "US"
	if me, merr := api.Me(ctx); merr == nil && me.Country != "" {
		country = me.Country
		log.Infof("account country: %s (%s)", me.Country, me.Product)
	} else if merr != nil {
		log.Warnf("could not fetch /v1/me: %v — defaulting country to %s", merr, country)
	}

	p, err := player.NewPlayer(&player.Options{
		Log:         log,
		Spclient:    sess.Spclient(),
		AudioKey:    sess.AudioKey(),
		Events:      sess.Events(),
		CountryCode: func() string { return country },
		// We never call SetPrimaryStream, so the audio output is
		// unused. AudioBackend is left blank.
	})
	if err != nil {
		return fmt.Errorf("player init: %w", err)
	}
	defer p.Close()

	arch, err := openArchive()
	if err != nil {
		return err
	}

	format := transcode.Format(strings.ToLower(f.format))
	if err := transcode.CheckEncoder(format); err != nil {
		return fmt.Errorf("ffmpeg cannot encode %s: %w", format, err)
	}

	lyrSource := f.lyricsSource
	if lyrSource == "" {
		lyrSource = cfg.LyricsSource
	}
	lyrChain, err := buildLyricsChain(sess, log, lyrSource, cfg.LyricsCacheDir, cfg.LyricsCacheMax)
	if err != nil {
		return fmt.Errorf("lyrics chain: %w", err)
	}

	dlOpts := download.Options{
		OutputDir:    f.output,
		Format:       format,
		BitrateKb:    f.bitrate,
		Archive:      arch,
		SkipExist:    f.skipExist,
		WriteLyrics:  f.withLyrics,
		RealTime:     f.realTime,
		Log:          log,
		Lyrics:       lyrChain,
		FFmpegStderr: logFile,
	}
	mgr := download.NewManager(sess, api, p, dlOpts)

	if f.liked {
		return mgr.Liked(ctx)
	}
	if f.followed {
		return mgr.Followed(ctx)
	}

	if tuiMode {
		return tui.Run(ctx, tui.Deps{API: api, Mgr: mgr, LogPath: logPath})
	}
	for _, arg := range args {
		if err := dispatch(ctx, mgr, arg); err != nil {
			log.Errorf("%s: %v", arg, err)
		}
	}
	return nil
}

func dispatch(ctx context.Context, m *download.Manager, arg string) error {
	ref, err := spotifyurl.Parse(arg)
	if err != nil {
		return err
	}
	switch ref.Kind {
	case spotifyurl.KindTrack:
		return m.Track(ctx, ref.ID, nil)
	case spotifyurl.KindAlbum:
		return m.Album(ctx, ref.ID)
	case spotifyurl.KindPlaylist:
		return m.Playlist(ctx, ref.ID)
	case spotifyurl.KindArtist:
		return m.Artist(ctx, ref.ID)
	default:
		return fmt.Errorf("unsupported kind: %s", ref.Kind)
	}
}

func buildLyricsChain(sess *session.Session, log *logx.Logger, source, cacheDir string, cacheMax int) (lyrics.Provider, error) {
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
	spot := &lyrics.SpotifyProvider{Sess: sess, Log: log}
	cached := &lyrics.CachedProvider{Inner: lyrics.NewLRCLIB(log), Cache: cache}
	var steps []lyrics.Step
	switch source {
	case "lrclib_only":
		steps = []lyrics.Step{{Name: "lrclib", Provider: cached}}
	case "spotify_only":
		steps = []lyrics.Step{{Name: "spotify", Provider: spot}}
	default: // spotify_first
		steps = []lyrics.Step{
			{Name: "spotify", Provider: spot},
			{Name: "lrclib", Provider: cached},
		}
	}
	return &lyrics.Chain{Steps: steps, Log: log}, nil
}

func openArchive() (*archive.Archive, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return archive.Open(filepath.Join(dir, appdir.Name, "archive.tsv"))
}

// resolveClientID returns the user's own Spotify Developer App client ID,
// or "" to fall back to the librespot session token for Web API calls.
func resolveClientID(fromFlag string) string {
	if fromFlag != "" {
		return fromFlag
	}
	if v := appdir.Getenv("CLIENT_ID"); v != "" {
		return v
	}
	return ""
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
	fmt.Fprintf(os.Stderr, `laya-spotify - download from Spotify (part of Laya)

USAGE
  laya-spotify [flags] <spotify-url-or-uri> ...
  laya-spotify -liked
  laya-spotify -followed
  laya-spotify              (interactive TUI)
  laya-spotify -logout

EXAMPLES
  laya-spotify https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT
  laya-spotify spotify:album:1DFixLWuPkv3KT3TnV35m3
  laya-spotify -format mp3 -bitrate 320 https://open.spotify.com/playlist/...

FIRST-TIME SETUP
  laya-spotify uses TWO Spotify logins on first run:
    1. Streaming login (browser) — for audio.
    2. Web API login   (browser) — for metadata, search, etc.
  Without your own Spotify Developer App, Web API calls share the
  global librespot token (may hit 429s). For a private quota:
    export LAYA_CLIENT_ID=<your client id>

CONFIG
  laya-spotify reads a YAML file at <user-config-dir>/laya/config.yml.
  Bootstrap one with:
    laya-spotify -write-config
  Then edit it. CLI flags override values in the file.

LOGS
  All logs (incl. ffmpeg stderr) go to <user-config-dir>/laya/laya.log.
  In TUI mode, live progress is streamed from this file to the screen.
  Tail it any time:
    tail -f ~/.config/laya/laya.log

FLAGS
`)
	flag.PrintDefaults()
}
