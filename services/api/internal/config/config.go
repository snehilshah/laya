// Package config reads laya's YAML config file. CLI flags override
// these values; built-in defaults apply when neither is set.
//
// Default location: ~/.config/laya/config.yml (Linux) or the
// platform-specific user-config dir on macOS/Windows.
//
// Example config.yml:
//
//	output: /home/me/Music/Spotify
//	format: ogg
//	bitrate: 320
//	real_time: true
//	lyrics: true
//	skip_existing: true
//	skip_archive: false
//	client_id: 00000000000000000000000000000000
//	log_level: info
package config

import (
	"errors"
	"fmt"
	"github.com/snehilshah/laya/services/api/internal/appdir"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Output       string `yaml:"output,omitempty"`
	Format       string `yaml:"format,omitempty"`
	Bitrate      int    `yaml:"bitrate,omitempty"`
	RealTime     *bool  `yaml:"real_time,omitempty"`
	Lyrics       *bool  `yaml:"lyrics,omitempty"`
	SkipExisting *bool  `yaml:"skip_existing,omitempty"`
	SkipArchive  *bool  `yaml:"skip_archive,omitempty"`
	ClientID     string `yaml:"client_id,omitempty"`
	LogLevel     string `yaml:"log_level,omitempty"`

	// LyricsSource selects the chain order: spotify_first (default),
	// lrclib_only, or spotify_only. LyricsCacheDir is the on-disk LRU
	// cache location (empty = <user-config-dir>/laya/lyrics-cache).
	// LyricsCacheMax caps the LRU entries (default 1000).
	LyricsSource   string `yaml:"lyrics_source,omitempty"`
	LyricsCacheDir string `yaml:"lyrics_cache_dir,omitempty"`
	LyricsCacheMax int    `yaml:"lyrics_cache_max,omitempty"`
}

// DefaultPath returns ~/.config/laya/config.yml on Linux.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, appdir.Name, "config.yml"), nil
}

// Load reads the config file at path. Returns a zero-value Config and
// nil error if the file does not exist — that's expected on first run.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	return &c, nil
}

// Bool unwraps a *bool from config, falling back to fallback if unset.
func Bool(p *bool, fallback bool) bool {
	if p == nil {
		return fallback
	}
	return *p
}

// WriteExample writes a commented example config to path if no file exists.
// Used by `laya-spotify -write-config` to bootstrap the user.
func WriteExample(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("config already exists: %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(example), 0o644)
}

const example = `# laya config — all keys optional. CLI flags override these.
# See README for full docs.

# Where to save downloads. Default: ~/Music/Laya
# output: /home/me/Music/Spotify

# Audio format: ogg | mp3 | m4a | opus | flac (flac is premium-only).
format: ogg

# Target bitrate kbps. Source ranges 96/160/320; output re-encoded to this.
bitrate: 320

# Throttle each download to playback speed (slower, lowers ban risk).
real_time: false

# Save synced .lrc lyrics next to each track.
lyrics: false

# Lyrics source order:
#   spotify_first — Spotify color-lyrics, fall back to LRCLIB (default)
#   lrclib_only   — skip Spotify entirely
#   spotify_only  — skip LRCLIB
# lyrics_source: spotify_first

# Disk cache for LRCLIB hits. Spotify hits are not cached.
# lyrics_cache_dir: ~/.config/laya/lyrics-cache
# lyrics_cache_max: 1000

# Skip a track if the destination file already exists.
skip_existing: true

# Skip a track if it appears in the archive (TSV history).
skip_archive: false

# Spotify Developer App Client ID. Optional. Without it, Web API calls
# use the shared librespot token (global rate limit; may 429). Set your
# own dev app's ID for a dedicated quota.
# client_id: 00000000000000000000000000000000

# Log level: error | warn | info | debug.
log_level: info
`
