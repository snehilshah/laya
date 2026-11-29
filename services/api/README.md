# Laya

A music downloader for Spotify (and Deezer). Download songs, albums, and playlists straight to your computer.

> You need a Spotify account. Premium gets you the highest quality (320 kbps). Free accounts get 160 kbps.

---

## Install

You need three things on your computer:

1. **Go** (version 1.25 or newer) — [install from go.dev](https://go.dev/dl/)
2. **ffmpeg** — handles audio encoding
3. A few small system libraries (Spotify's audio is encrypted Vorbis/FLAC; these decode it)

### macOS

```sh
brew install go ffmpeg libogg libvorbis flac mpg123
```

### Linux (Debian / Ubuntu)

```sh
sudo apt install golang ffmpeg libogg-dev libvorbis-dev libflac-dev libmpg123-dev libasound2-dev
```

### Linux (Fedora)

```sh
sudo dnf install golang ffmpeg libogg-devel libvorbis-devel flac-devel mpg123-devel alsa-lib-devel
```

### Windows

Use WSL2 (Ubuntu) and follow the Linux instructions. A native Windows build works but the audio C libraries are awkward to install.

---

## Build

From the project folder:

```sh
make build     # -> bin/laya-spotify, bin/laya-deezer
```

This produces `bin/laya-spotify` and `bin/laya-deezer`. On Homebrew/Linuxbrew the Makefile adds brew's `pkg-config` path automatically. Move it anywhere on your `PATH` (e.g. `~/.local/bin/`) if you want to run it from anywhere.

---

## One-time setup

Nothing required. Without a client ID of your own, Web API calls (metadata, search, playlists) use the librespot session token.

### When you'd want your own Developer App

The librespot token is rate-limited globally — every go-librespot user shares it. If you download large libraries you may hit `429`s.

To get your own private quota, create a Spotify Developer App and tell Laya to use it:

1. Go to **<https://developer.spotify.com/dashboard>** → **Create app**.
2. Name: anything. Description: anything bland (avoid the word "download"). Redirect URIs: add all of `http://127.0.0.1:8888/callback`, `http://127.0.0.1/callback`, `http://localhost/callback`. APIs: **Web API**.
3. Open the app → **Settings** → copy the **Client ID**.
4. Either:

   ```sh
   export LAYA_CLIENT_ID="paste-your-client-id-here"
   ```

   (add to `~/.zshrc`) or pass `-client-id <id>` per run, or set it in the config file (see below).

---

## Config file

Bootstrap one with:

```sh
./bin/laya-spotify -write-config
```

That drops a commented example at `~/.config/laya/config.yml`. Edit it; every key is optional. Example:

```yaml
output: /home/me/Music/Spotify
format: mp3
bitrate: 320
real_time: true
lyrics: true
skip_existing: true
skip_archive: false
# client_id: 00000000000000000000000000000000
log_level: info
```

CLI flags always override the config. Built-in defaults apply when neither sets a value.

To use a different config path:

```sh
./bin/laya-spotify -config /path/to/my.yml
```

---

## Logs

Everything (incl. ffmpeg's chatter) goes to `~/.config/laya/laya.log`. In TUI mode the same lines stream live onto the download screen. Watch from another terminal:

```sh
tail -f ~/.config/laya/laya.log
```

If a download fails with a panic, the full Go stack trace lands in this file.

---

## First run — log in

```sh
./bin/laya-spotify https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT
```

The first time you run it, Laya opens **two browser logins** in sequence:

1. **Streaming login** — gives Laya access to the audio stream.
2. **Web API login** — gives Laya access to your playlists, liked songs, search, etc., using *your own* Spotify Developer App (see setup above).

For each one, Laya prints a URL — open it, log in, click **Agree**, and you're sent back to a local "login successful" page. Done. The next time you run Laya, no logins needed.

Both logins are cached at `~/.config/laya/` (or the equivalent on macOS / Windows).

If you want to log out and clear both:

```sh
./bin/laya-spotify -logout
```

---

## Use it

### Download a single track

```sh
./bin/laya-spotify https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT
```

### Download an album

```sh
./bin/laya-spotify https://open.spotify.com/album/1DFixLWuPkv3KT3TnV35m3
```

### Download a playlist

```sh
./bin/laya-spotify https://open.spotify.com/playlist/37i9dQZF1DXcBWIGoYBM5M
```

### Download every album by an artist

```sh
./bin/laya-spotify https://open.spotify.com/artist/4Z8W4fKeB5YxbusRsdQVPb
```

### Download your liked songs

```sh
./bin/laya-spotify -liked
```

### Download all artists you follow

```sh
./bin/laya-spotify -followed
```

### Browse interactively (TUI)

```sh
./bin/laya-spotify
```

A full-screen terminal UI opens. Navigate with:

| Key | Action |
|---|---|
| `↑` / `↓` (or `j` / `k`) | Move selection |
| `Enter` | Select / open / download |
| `Esc` (or `Backspace`) | Go back one screen |
| `q` | Quit (from menu) |
| `Ctrl-C` | Quit from anywhere |

Screens: **Menu → Search input → Results list → Action (Download / Back) → Live progress**. You can paste a Spotify URL from the menu too.

### Spotify URIs work too

You don't need the full URL. Any of these work:

```
spotify:track:4cOdK2wGLETKBW3PvgPWqT
spotify:album:1DFixLWuPkv3KT3TnV35m3
spotify:playlist:37i9dQZF1DXcBWIGoYBM5M
```

You can also pass several at once:

```sh
./bin/laya-spotify <url1> <url2> <url3>
```

---

## Where do files go?

By default: `~/Music/Laya/`.

Use `-out` to change it:

```sh
./bin/laya-spotify -out ~/Downloads/music https://open.spotify.com/album/...
```

The layout is:

```
~/Music/Laya/
├── Artist Name/
│   └── Album Name/
│       ├── 01 - First Track.ogg
│       └── 02 - Second Track.ogg
└── Some Playlist/
    ├── 001 - Artist - Song.ogg
    └── 002 - Other Artist - Other Song.ogg
```

---

## File formats

Default is **OGG Vorbis** — same as what Spotify streams. No quality loss.

If you want a different format:

```sh
./bin/laya-spotify -format mp3 https://open.spotify.com/track/...
./bin/laya-spotify -format m4a https://open.spotify.com/track/...
./bin/laya-spotify -format flac https://open.spotify.com/track/...   # premium only
./bin/laya-spotify -format opus https://open.spotify.com/track/...
```

Available: `ogg`, `mp3`, `m4a`, `opus`, `flac`.

---

## Synced lyrics

Add `-lyrics` to also save a `.lrc` file (synced with the song):

```sh
./bin/laya-spotify -lyrics https://open.spotify.com/album/...
```

This works with any media player that supports `.lrc` (most do).

---

## Avoid getting rate-limited

Spotify is aggressive about rate-limiting accounts that download faster than they could possibly play. For large libraries, use **real-time mode** — Laya will pace each download to match the song's actual length, so to Spotify it looks like you're just listening.

```sh
./bin/laya-spotify -real-time -liked
```

It's slower (a 3-minute song takes 3 minutes), but much safer for long downloads or burner accounts.

---

## Skip songs you already have

By default, Laya won't re-download a file that already exists on disk.

For a stronger check (tracks every download you've ever made, even if you renamed or moved the file):

```sh
./bin/laya-spotify -skip-archive https://open.spotify.com/playlist/...
```

The history lives at `~/.config/laya/archive.tsv`.

---

## All options

```sh
./bin/laya-spotify -h
```

---

## Troubleshooting

**"command not found: laya-spotify"** — You haven't moved the binary to a folder on your `PATH`. Run it as `./bin/laya-spotify` from the project folder, or `cp bin/laya-spotify ~/.local/bin/`.

**"Package ogg was not found"** during build — Install the system audio libraries listed under **Install**.

**"ffmpeg: not found"** when downloading — Install ffmpeg.

**"failed authenticating accesspoint"** — Your saved login expired. Run `./bin/laya-spotify -logout`, then try again.

**Account terminated message** — Spotify can rate-limit or terminate accounts that download too aggressively. Use a burner account if you're downloading large libraries, and run with `-real-time` to download at playback speed.

**"bitrate downgrade" or "format downgrade" warning** — Spotify served a lower-quality version than you asked for. This usually means you're on a Free account (which caps at 160 kbps) or the track isn't available in the format you wanted (e.g. FLAC) in your region.

**"INVALID_CLIENT: Invalid redirect URI"** — In your Developer App's settings, add additional redirect URIs: `http://127.0.0.1/callback` and `http://localhost/callback`. Save and retry.

**Still hitting 429 rate limits even with my own client ID** — Spotify Developer Apps start in "Development Mode" with a quota of 25 user actions per day. Either request "Extended Quota Mode" from Spotify on your app's dashboard, or wait 24 hours. Real-time mode (`-real-time`) also helps.

---

## Disclaimer

For educational and personal use. Don't redistribute downloaded music. You are responsible for following Spotify's terms of service and the copyright laws where you live.

---

## How does it work?

See [DESIGN.md](DESIGN.md) for the full technical breakdown — Spotify's protocols, the librespot library, the audio pipeline, all of it.

Laya is inspired by and rewritten from the Python [Zotify](https://github.com/zotify-dev/zotify) and [deemix-js](https://github.com/bambanah/deemix).
