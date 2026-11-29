# Laya

Music downloader for Spotify and Deezer: Go services (one per source) and a React web UI.

## Quick start

```sh
# 1. System deps
#    Debian/Ubuntu:
sudo apt install -y libogg-dev libvorbis-dev libflac-dev libmpg123-dev libasound2-dev ffmpeg pkg-config
#    or Homebrew/Linuxbrew:
brew install libogg libvorbis flac mpg123 alsa-lib ffmpeg pkg-config

# 2. Toolchain: Go 1.26+, Node 24+, pnpm (corepack enable)

# 3. Install JS deps and launch everything
pnpm install
make start          # or: pnpm start
```

`make start` builds the Go binaries if they're missing or stale and installs the web
dependencies. It then launches:

- `laya-spotify serve` on `:8080` (Spotify API)
- `laya-deezer serve` on `:8081` (Deezer API)
- the Vite dev server on `:5173` (web UI)

Open `http://localhost:5173`. Logs are written to `.run/{spotify,deezer,web}.log`. Ctrl-C stops everything.
Override the ports with `SPOTIFY_PORT`, `DEEZER_PORT` and `WEB_PORT`.

## Commands

| Command            | What it does                                    |
| ------------------ | ----------------------------------------------- |
| `make start`       | Build if needed and run all three services      |
| `make build`       | Build `services/api/bin/*` and `apps/web/dist`  |
| `make test`        | Go tests + web typecheck                        |
| `make logs`        | Tail all service logs                           |
| `pnpm dev:web`     | Web dev server only                             |
| `make -C services/api build` | Go binaries only                      |

On Homebrew/Linuxbrew, the Go Makefile adds brew's `pkg-config` path for the cgo audio libraries automatically.

## Configuring (one time)

The web app keeps credentials in the browser's localStorage. The servers never persist them.
Go to `/settings`.

### Deezer

Paste your **ARL cookie** (192-char hex). Browser DevTools → Application → Cookies →
`www.deezer.com` → `arl`.

### Spotify

1. **First-time login.** On this machine, run:

   ```sh
   services/api/bin/laya-spotify -callback-port 8888
   ```

   A browser tab opens for Spotify OAuth. Approving it writes
   `~/.config/laya/credentials.json`. Your password never passes through the binary.

2. **Paste the credentials** from `~/.config/laya/credentials.json` into Settings → Spotify.

**Optional:** paste your own client ID from
[developer.spotify.com/dashboard](https://developer.spotify.com/dashboard) under "Spotify Developer
Client ID". Without one, the server uses the shared librespot token, whose rate limit is global and may
return `429` under load.

## Error handling

Every server endpoint returns a structured envelope on failure:

```json
{
  "error": {
    "code": "deemix_login",
    "message": "deemix: ARL rejected by Deezer (USER_ID=0)...",
    "detail": "optional stack trace or raw cause"
  }
}
```

The web client shows `error.message` in a toast. Failures never return an empty body: even an unhandled
panic returns a 500 with the panic message and stack trace (see `serve.Recover`).

## Layout

```
apps/web/                 React + Vite + Tailwind (pnpm workspace package `laya-web`)
services/api/             Go module github.com/snehilshah/laya/services/api
  cmd/laya-spotify/       Spotify CLI + HTTP server
  cmd/laya-deezer/        Deezer CLI + HTTP server
  internal/appdir/        Config dir / env var naming
  internal/serve/         HTTP handlers (structured error envelope, jobs)
  internal/deemix/        Deezer gateway/media/public APIs + Blowfish decrypt
  internal/webapi/        Spotify Web API client
  internal/webauth/       OAuth PKCE for the user's own Dev client ID (optional)
  internal/auth/          librespot session login
start.sh                  Multi-process launcher (used by `make start`)
```

For the design rationale, see [`services/api/ARCHITECTURE.md`](services/api/ARCHITECTURE.md),
[`services/api/DESIGN.md`](services/api/DESIGN.md) and [`services/api/AGENTS.md`](services/api/AGENTS.md).

## Upstreams we track

- Spotify: [`devgianlu/go-librespot`](https://github.com/devgianlu/go-librespot). The original Python Zotify is no longer maintained.
- Deezer: [`bambanah/deemix`](https://github.com/bambanah/deemix), the maintained deemix-js fork. Laya's Deezer side is a Go port of its protocol code.

## Troubleshooting

- **`deemix: ARL rejected by Deezer (USER_ID=0)`**: your ARL is stale. Copy it again from the browser cookie.
- **Spotify `429 rate limited`**: set a Spotify Developer Client ID (Settings → Spotify, or `LAYA_CLIENT_ID`).
- **`Package ogg was not found`**: install the audio `-dev` libraries above, or put brew on your `PATH`.
- **`ffmpeg: not found`**: install ffmpeg.
- **First Go build is slow**: cgo is compiling vorbis/flac/ogg/alsa. Later builds use the cache.
- **Port in use**: set `SPOTIFY_PORT`, `DEEZER_PORT` or `WEB_PORT` before `make start`.

## Disclaimer

For personal and educational use. Don't redistribute downloaded music. You are responsible for following
the services' terms and your local copyright law.
