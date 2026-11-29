# Laya — Design

A from-scratch Go rewrite inspired by the original Python Zotify. This document is for someone who wants to understand *how* Laya works end-to-end, not just how to use it. If you only want to download music, read `README.md`.

---

## 1. The problem

Spotify streams encrypted OGG Vorbis or FLAC audio to its official clients over a custom binary protocol called **librespot** (named after the open-source clean-room implementation). The Web API alone never exposes raw audio — it only returns metadata and 30-second MP3 previews.

A downloader therefore needs **two simultaneous Spotify interfaces**:

| Interface | What it gives you | Implementation |
|---|---|---|
| librespot protocol | Encrypted track bytes + AES key | `github.com/devgianlu/go-librespot` |
| Spotify Web API | Track/album/playlist metadata, search, lyrics | Plain HTTPS, Bearer token reused from librespot |

The original Zotify did exactly this, using `librespot-python` (long dead, on an abandoned `rewrite` branch). We use the actively-maintained Go port instead.

---

## 2. Why `devgianlu/go-librespot`

There are two candidates in Go:

| Library | License | Status | Why we picked / skipped |
|---|---|---|---|
| `devgianlu/go-librespot` | GPL-3.0 | v0.7.1, Feb 2026 | **Chosen.** Active, modern OAuth (login5), zeroconf support, well-tested. |
| `art-media-platform/librespot-go` | MIT | No releases, old proto v1 | Skipped — risk of protocol drift, no recent releases. |

GPL-3.0 is fine here: we ship a CLI binary, not a library. End users don't care; redistributors must abide by GPL.

The trade-off: `devgianlu/go-librespot` is *designed* as a Spotify Connect daemon (`cmd/daemon`), not as an embedding library. Its public packages (`session`, `player`, `audio`, `spclient`) work fine when wired directly, but the API isn't optimized for our "fetch and dump audio" use case. We work around this by:

1. Creating a `*player.Player` with no real audio output backend.
2. Calling `player.NewStream(...)` to set up decryption and codec.
3. Reading directly from `stream.Source.Read([]float32)` until EOF.
4. Never calling `Player.SetPrimaryStream(...)` so the player's playback loop stays idle.

---

## 3. Authentication — why it's better than old Zotify

Old Zotify asked the user for **username + password** and passed them straight to librespot. Spotify quietly killed that path in 2024; today, only OAuth tokens and stored credential blobs work. That is why the Python project no longer authenticates at all.

Laya uses two flows, chosen automatically based on whether `credentials.json` exists:

### 3.1 First run — interactive OAuth (PKCE)

1. We call `session.NewSessionFromOptions` with `InteractiveCredentials{CallbackPort}`.
2. The library spins up a local HTTP server on `127.0.0.1:<port>/login` and prints an authorization URL.
3. The user opens that URL in a browser and approves access to their Spotify account.
4. Spotify redirects to the local callback with an authorization `code`.
5. The library exchanges the code (with the PKCE verifier) for an access token.
6. That access token is used to authenticate the accesspoint and login5.
7. The library returns a fully authenticated `Session`.

The user *never types a password into our app*. The credential exchange happens entirely in Spotify's domain via the browser.

### 3.2 Subsequent runs — stored credentials

After step 7 above, we call `sess.StoredCredentials()` which returns a binary blob representing a long-lived refresh material. We save it to `~/.config/laya/credentials.json` along with the username and device ID.

On future runs:

1. We load the blob from disk.
2. Pass `session.StoredCredentials{Username, Data}` to `NewSessionFromOptions`.
3. No browser, no prompt. Silent reauth.

If Spotify ever invalidates the blob, the user runs `laya-spotify -logout` and re-authorizes.

### 3.3 Device ID persistence

The Spotify accesspoint binds sessions to a `device_id` (20-byte hex). If that ID changes between runs, login may force a re-OAuth. We therefore generate the ID on first login and persist it next to the credentials. Same `device_id` for the lifetime of the credentials file.

---

## 4. The single-track download pipeline

```
spotify URL/URI
   │
   ▼
spotifyurl.Parse  →  Ref{Kind, ID}
   │
   ▼
webapi.Track(ID)  →  metadata (name, artists, album, cover URLs, ...)
   │
   ▼
librespot.SpotifyIdFromBase62(ID)
   │
   ▼
player.NewStream(ctx, http, spotID, bitrate, 0)
   │     ├─ getUnrestrictedTrack  →  best track variant (region-aware)
   │     ├─ ExtendedMetadataSimple  →  AudioFile list
   │     ├─ selectBestMediaFormat  →  closest bitrate match
   │     ├─ retrieveAudioKey  →  AES key for this file
   │     ├─ ResolveStorageInteractive  →  CDN URL
   │     ├─ httpChunkedReader  →  HTTP range reads
   │     ├─ audio.NewAesAudioDecryptor  →  AES-CTR decryption
   │     └─ vorbis.New / flac.New  →  PCM decoder
   │
   ▼
stream.Source  (librespot.AudioSource — Read([]float32))
   │
   ▼
transcode.Encode
   │     ├─ ffmpeg -f f32le -ar 44100 -ac 2 -i pipe:0
   │     ├─ -i <cover.jpg> -map 0:a -map 1:v -disposition:v attached_pic
   │     ├─ -c:a <codec>  -b:a <bitrate>
   │     ├─ -metadata title=... artist=... album=... ...
   │     └─ <output.ext>
   │
   ▼
archive.Add(trackID)
```

The PCM-to-ffmpeg bridge in `internal/transcode/transcode.go` reads float32 samples in 4KB chunks, converts them to little-endian bytes (`binary.LittleEndian` + `math.Float32bits`), and writes to ffmpeg's stdin. ffmpeg handles encoding *and* metadata/cover embedding in one pass — no separate `music_tag` step.

---

## 5. Web API integration — two tokens, two domains

Originally Laya reused `Session.WebApi(...)` for every Web API request — the librespot session already produces a Bearer token, so why not?

**Why not:** that bearer derives from go-librespot's hard-coded client ID, which is shared globally with every go-librespot user. Spotify rate-limits Web API traffic on that token aggressively. The very first `/v1/search` call from a fresh session was getting `HTTP 429: API rate limit exceeded`.

ncspot (Rust) solved this years ago by running **two parallel OAuth flows**: one with librespot's client ID for streaming, and one with their own Spotify Developer App's client ID for the Web API. We do the same — except we don't ship a client ID; the user provides their own. That way the quota belongs entirely to them.

| Endpoint | Domain | Token used | Implementation |
|---|---|---|---|
| `/v1/tracks/*`, `/v1/albums/*`, `/v1/playlists/*`, `/v1/search`, `/v1/me/*`, `/v1/artists/*/albums` | `api.spotify.com` | **User's Spotify Developer App token** (`internal/webauth`) | Plain `http.Client` with `Authorization: Bearer <token>` |
| `/color-lyrics/v2/track/{id}` | `spclient.wg.spotify.com` | **librespot session token** | `sess.WebApi(...)` (the lyrics endpoint is internal and rejects developer tokens) |

### 5.1 The dev-token OAuth flow

`internal/webauth/webauth.go` implements a standard OAuth 2.0 PKCE flow against Spotify's `accounts.spotify.com/authorize` endpoint:

1. Generate a PKCE verifier and a random state.
2. Open a random free local port (`127.0.0.1:N`) and register `http://127.0.0.1:N/callback` as the redirect URI.
3. Print the auth URL and try to launch the user's browser (`xdg-open` on Linux, `open` on macOS, `rundll32 url.dll,FileProtocolHandler` on Windows).
4. Wait for the callback containing the authorization code.
5. Exchange the code (with the PKCE verifier) for an `oauth2.Token`.
6. Cache it at `~/.config/laya/webapi_token.json`.

On subsequent runs the cache is loaded. If the access token is expired but a `refresh_token` is present, `oauth2.TokenSource` refreshes silently. If refresh fails (e.g. revoked), we fall back to a fresh browser login.

### 5.2 Why the user provides the client ID

Three options were considered:

1. **Hardcode a Laya-owned client ID.** Rejected: Laya is a downloader; Spotify would revoke our app the moment they noticed. Also, the quota would still be one bucket shared by all users.
2. **Auto-create a dev app per user.** Not possible — Spotify has no public API to register apps.
3. **Have the user create their own app and paste the client ID.** This is what ncspot does, and it works long-term because the app belongs to the user, not to us. Spotify can't punish "Laya" for the actions of users running their own apps.

The setup is a one-time ~60-second flow documented in `README.md`. Client ID can be passed as `-client-id` or via the `LAYA_CLIENT_ID` env var.

### 5.3 Endpoints

We hit:

| Endpoint | Purpose |
|---|---|
| `/v1/tracks/{id}` | Single-track metadata |
| `/v1/albums/{id}` + `/v1/albums/{id}/tracks` | Album metadata + paginated tracks |
| `/v1/playlists/{id}` + `/v1/playlists/{id}/tracks` | Playlist metadata + paginated tracks |
| `/v1/artists/{id}/albums` | Discography (paginated) |
| `/v1/me/tracks` | Liked songs |
| `/v1/me/following?type=artist` | Followed artists |
| `/v1/search?q=...&type=...` | Search |
| `/color-lyrics/v2/track/{id}` | Synced lyrics (internal, not in the public docs) |

All paginated endpoints follow the same loop: `limit=50 (or 100)`, `offset += limit`, stop when `next == ""` or `len(items) < limit`.

---

### 6.1 TUI architecture

`internal/tui` uses [Bubble Tea](https://github.com/charmbracelet/bubbletea) with the standard model/update/view pattern.

A single `root` model holds five child models (`menuModel`, `searchModel`, `resultsModel`, `actionModel`, `progressModel`) and a `screen` enum that decides which child renders. `root.Update` dispatches `tea.KeyMsg` to the active screen's update function, with two exceptions hoisted to the root:

- `Ctrl-C` always quits.
- Async result messages (`searchDoneMsg`, `downloadDoneMsg`) route directly regardless of current screen, so the user can navigate away from a long-running download without losing the result.

Screen transitions are method calls on `root` (`goMenu`, `goSearch`, `goResults`, `goAction`, `goProgress`) that reset child state and clear the global error banner — keeping every back/cancel path consistent.

Long operations (search, downloads) run inside `tea.Cmd` closures that capture the outer `context.Context`. The Bubble Tea runtime executes them off the main goroutine and posts results back as messages. The user can hit `Ctrl-C` to cancel via the shared context.

The `internal/` convention enforces that no external Go module can import these packages — they are private to this binary by design.

---

## 7. Output paths

Default templates (no user templating yet):

| Mode | Path under `-out` |
|---|---|
| Single / album track | `{artist}/{album}/{trackNum} - {title}.{ext}` |
| Playlist | `{playlist}/{trackNum} - {artist} - {title}.{ext}` |
| Liked Songs | `Liked Songs/{trackNum} - {artist} - {title}.{ext}` |

Forbidden characters are scrubbed (`/\:*?"<>|` + control bytes). Names are trimmed but Unicode is preserved.

---

## 8. Duplicate detection

We avoid double downloads two ways:

1. **`-skip-existing` (default ON)** — checks if the output file already exists. Cheap, but renaming or moving a file invalidates this.
2. **`-skip-archive`** — checks `~/.config/laya/archive.tsv`, an append-only log of every track ID ever downloaded by the binary. Surviving renames.

A track is skipped if *either* check matches.

---

## 9. Bitrate handling

go-librespot's `player.NewStream` takes a `bitrate int` in kbps. The selector picks the closest available variant. Spotify ships 96 / 160 / 320 for Vorbis. We round the user's `-bitrate` flag to the nearest of those three. 320 requires a Premium account; free accounts get bumped down to 160.

FLAC is only available for premium subscribers in regions where Spotify rolled it out. Pass `-format flac` and let `selectBestMediaFormat` pick FLAC if present, otherwise it falls back to Vorbis.

---

## 10. Real-time throttling

`-real-time` paces every track's download so the elapsed wall-clock time matches the track's actual duration. A 3-minute song takes 3 minutes to download.

Implementation: `transcode.RealtimeReader` wraps the `librespot.AudioSource` and after each `Read(p []float32)` computes expected elapsed time from total samples read (`samples / (44100 * 2)` seconds) and sleeps if we are ahead.

Why this matters: Spotify rate-limits and terminates accounts that download at non-human speeds. To Spotify, real-time mode is indistinguishable from someone listening to their library back-to-back. The trade-off is obvious — bulk downloads take as long as listening to the music — but for large libraries on a primary account, it is the only safe option.

## 11. Surfacing downgrades

The original Python Zotify silently accepted whatever Spotify served. Laya instead warns loudly:

- **Bitrate rounding** (one-time, at startup): `-bitrate 256` isn't a Spotify-native value. The library rounds to the nearest of 96/160/320 for *source selection*, then ffmpeg re-encodes to the requested bitrate. The warning makes this explicit so users don't think they got a true 256 kbps source.
- **Bitrate downgrade** (per-track): after `player.NewStream`, we compare `player.GetFormatBitrate(*stream.File.Format)` against the requested kbps. If lower, we warn — almost always means a Free account asked for 320 and got 160.
- **Format downgrade** (per-track): if the user requested FLAC but the server returned Vorbis, we warn. (For lossy targets we don't bother checking — we re-encode anyway, so the source format is irrelevant.)

All warnings name the specific track so the user can decide whether to re-download.

## 12. What is intentionally missing

These were in the original Python Zotify but cut from Laya:

- **Configurable output templates** — the original Python Zotify let users define `{artist}/{album}/{track}` patterns. Hardcoded defaults are enough for v1; add `text/template` later.
- **Podcast/episode downloads** — go-librespot supports episode streams, but the metadata flow is different enough that I'd rather add it as a second pass than half-implement it now.
- **MPRIS / Spotify Connect** — out of scope for a downloader.

---

## 13. Known gotchas

- **First build is slow.** cgo against libogg/libvorbis/libflac compiles a lot of C.
- **ffmpeg must be on `PATH`.** No bundled binary.
- **Spotify will rate-limit aggressive downloaders.** `-skip-existing` and the archive both help avoid hammering the API on repeat runs.
- **Premium-only files.** 320 kbps Vorbis and FLAC are gated server-side. If you ask for `-bitrate 320` on a free account, you silently get 160.
- **The credentials blob is a bearer-equivalent.** Anyone with `credentials.json` can act as you on Spotify. The file is written `0600` but back it up at your own risk.
