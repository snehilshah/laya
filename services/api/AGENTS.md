# AGENTS.md

## What this project is

Laya is a music downloader for Spotify and Deezer. It opens a librespot session to read encrypted audio directly from Spotify's CDN (or decrypts Deezer streams via Blowfish), and uses the respective Web APIs for metadata. Inspired by the original Python Zotify and deemix-js, rewritten from scratch in Go.

## Architecture (Go rewrite)

The Go binary uses **`github.com/devgianlu/go-librespot`** (v0.10.7+) — chosen over `art-media-platform/librespot-go` because it's actively maintained, has modern auth (login5 + zeroconf), and ships v-tagged releases.

### Three Spotify channels

1. **Audio streaming** — via `player.NewStream(ctx, http, spotID, bitrate, 0)`. Returns `*player.Stream` whose `Source` is an `AudioSource` yielding decoded float32 PCM at 44.1 kHz stereo. Uses the librespot session.
2. **Web API (`api.spotify.com/v1/*`)** — uses a *separate* OAuth 2.0 PKCE flow against the user's own Spotify Developer App. Lives in `internal/webauth/`. Token cached at `~/.config/laya/webapi_token.json`, auto-refreshed via `golang.org/x/oauth2`. This is the only way to avoid 429s — the librespot bearer is rate-limited globally because its client ID is shared by every go-librespot user.
3. **Lyrics (`spclient.wg.spotify.com/color-lyrics/*`)** — internal endpoint, only honors the librespot session's token. Falls back to `sess.WebApi(...)`.

Client ID source order: `-client-id` flag → `LAYA_CLIENT_ID` env var. There is no hardcoded default — user-owned only, see ncspot's approach.

### Auth flow (better than legacy Zotify)

Legacy Zotify used user+password, which Spotify removed in 2024. Current flow in `internal/auth/auth.go`:

- First run: `session.InteractiveCredentials{CallbackPort}` → library starts local HTTP server, prints OAuth URL, user logs in via browser, library exchanges PKCE code for tokens. **No password ever touches our binary.**
- Subsequent runs: load `credentials.json` (username + opaque blob + device_id), pass as `session.StoredCredentials`. Silent.
- `laya-spotify -logout` deletes the credentials file.

Device ID is generated once and persisted alongside credentials — changing it forces re-OAuth.

### Per-track pipeline

```
spotify URL → spotifyurl.Parse
   → webapi.Track(id) (metadata)
   → librespot.SpotifyIdFromBase62 + player.NewStream (decryption + decoder)
   → stream.Source.Read([]float32) PCM
   → transcode.Encode: ffmpeg -f f32le pipe → encode + embed cover + write metadata
   → archive.Add (TSV history)
```

The PCM→ffmpeg bridge in `internal/transcode/transcode.go` is the only non-obvious part: float32 samples are converted to little-endian bytes via `math.Float32bits` and streamed to ffmpeg's stdin. ffmpeg does both encoding and tagging in one pass.

### Why we never call `Player.SetPrimaryStream`

We don't play audio — only download it. `player.NewPlayer` requires an output-factory callback, but the output is only invoked from `SetPrimaryStream`. By calling only `NewStream` and reading `Source` directly, we get all the decryption + decoding machinery without needing a real audio backend (ALSA/PulseAudio).

## Logging contract

- Logger always writes to `<user-config-dir>/laya/laya.log` (created if missing).
- In CLI mode it ALSO writes to stderr (via `io.MultiWriter`).
- In TUI mode (no args, no `-liked`/`-followed`) it writes ONLY to the log file — stderr would scramble Bubble Tea's alt-screen.
- ffmpeg's stderr is always piped to the same log file via `transcode.Options.StderrSink`.
- TUI's progress screen tails the log file and renders new lines live.
- All `tea.Cmd` closures and `download.Manager.Track` have `defer recover()` blocks that turn panics into proper error messages with full stack traces in the log.

If you add new long-running operations, follow the same pattern: panic-recover → log stack → return error message. Never let a goroutine panic kill the program silently.

## TUI conventions

When adding new screens to `internal/tui`: The current focus of this application is to allow downloading via the web app

- New screen = new value in the `screen` enum, new `*Model` struct, new `update*`/`go*` pair on `root`.
- Esc/Backspace must navigate one level back. Ctrl-C must quit. Don't break that — it's the only consistent UX guarantee.
- Long operations go through `tea.Cmd` closures returning typed `*DoneMsg` structs routed in `root.Update` before the per-screen dispatch.
- Use `lipgloss` styles from `styles.go` rather than inlining ANSI escapes.

## Build & run

System dependencies (Linux/Debian): `libogg-dev libvorbis-dev libflac-dev libmpg123-dev libasound2-dev ffmpeg`. The `vorbis`, `flac` and `mp3` Go packages use cgo against these.

```sh
make spotify   # -> bin/laya-spotify
./bin/laya-spotify -h
```

First build is slow (cgo compiles a lot of C). Subsequent builds are fast.

## Things to know before editing

- **`device_id` is sticky**: don't regenerate on every run. Spotify ties session caching to it; rotation forces re-auth.
- **Bitrate selection**: `player.NewStream` accepts 96/160/320 for Vorbis. Other values get rounded to the nearest. Premium-only formats (320 Vorbis, FLAC) silently downgrade for free accounts.
- **PCM is float32 stereo at 44100 Hz** — never anything else. Hardcoded in `internal/transcode/transcode.go`.
- **Web API pagination** uses `next` URL OR `len(items) < limit` as the stop condition. Some endpoints return `next: ""` on the last page; some don't. Both checks together are safer.
- **Lyrics endpoint** (`/color-lyrics/v2/track/{id}`) is internal, not documented. It returns 404 for tracks without lyrics — treat that as "no lyrics," not an error.

## Loud-on-downgrade contract

Whenever Spotify gives us something different from what the user asked for, we warn — never silently. Three downgrade paths exist:

1. **Bitrate rounding** in `download.NewManager`: requested kbps isn't 96/160/320 → log once at startup.
2. **Bitrate downgrade** in `Manager.warnOnDowngrade`: after `player.NewStream`, server returned a lower-bitrate Vorbis source than asked (typical: Free account asked 320, got 160).
3. **Format downgrade** in `Manager.warnOnDowngrade`: user asked FLAC, server returned Vorbis (typical: track not Premium-Hifi-licensed in this region).

If you add new transcode targets or quality settings, keep this contract — silent fallback is a regression.

## Real-time mode

`-real-time` paces downloads at playback speed via `transcode.RealtimeReader`. The throttle wraps the `AudioSource` and sleeps after each `Read` so total elapsed time tracks `samples / (SampleRate * Channels)`. This is the anti-ban feature from the legacy Python Zotify — Spotify treats real-time downloads as ordinary listening.

When adding alternate decode paths (e.g. raw OGG dump without re-encode), the throttle must wrap the same `PCMReader` interface — keep it codec-agnostic.

## Things intentionally not implemented

- Podcasts/episodes (go-librespot supports them, but metadata flow diverges from tracks — add as second pass).
- Configurable output templates (hardcoded patterns in `internal/download/download.go:buildPath`).
- Spotify Connect / MPRIS (out of scope for a downloader).

See [DESIGN.md](DESIGN.md) for the full architectural rationale.
