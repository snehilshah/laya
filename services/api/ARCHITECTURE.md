# Architecture & Working

A from-scratch walkthrough of this repo for someone who knows Go well but has never seen the Spotify or Deezer protocols. Read `DESIGN.md` first if you only care about the original Spotify-side rewrite story; this doc covers the **whole** stack: Spotify CLI, Deezer CLI, serve-mode HTTP, web app, and the reasoning behind each major choice.

> Working assumption: you're comfortable reading Go and a little TypeScript, but you have not opened a Spotify or Deezer protocol document before. We will fill those gaps inline.

---

## 1. The shape of the problem

Both Spotify and Deezer ship music **encrypted from their CDN edge**. There is no public REST endpoint that returns raw, decoded MP3 / FLAC bytes for a logged-in user. So a downloader has to do four things, in this order, for every track:

1. **Authenticate** as a real subscriber so the backend will hand you keys.
2. **Look up metadata** (title, artist, cover, the per-track encryption hints).
3. **Open the encrypted stream** from a CDN URL the backend signs/hashes for you.
4. **Decrypt + re-encode + tag** to a normal audio file on disk.

Spotify and Deezer disagree on almost every detail of those four steps, but the **shape** is the same. That symmetry is what lets us share `internal/transcode`, `internal/archive`, `internal/lyrics`, and `internal/serve` between two otherwise independent pipelines.

### 1.1 Why a single repo, two binaries

```
cmd/laya-spotify   — Spotify side
cmd/laya-deezer   — Deezer side
internal/…   — shared + service-specific packages
```

We rejected one unified `music-dl spotify | deemix` CLI because the two services have wildly different auth UX (OAuth browser dance vs. paste-a-cookie). Forcing them into the same `flag.FlagSet` would make `-h` confusing and increase the chance one side's auth change ripples into the other. Two `main` packages, one `internal/`. Each binary statically links only what it needs.

### 1.2 Why Go end-to-end (not Node for Deezer)

The original `deemix` is Node.js (`remix-dev/deemix-js/`). We did **not** wrap it. Reasons:

- One toolchain end-to-end. No N JS runtimes lying around for one user.
- We already had `internal/transcode` (ffmpeg wrapper) and `internal/archive` from the Spotify side. Re-using them in Go is one import; from Node it's a subprocess.
- Long-running serve-mode benefits from Go's HTTP + goroutine model. Node would need extra orchestration for backpressure on the encrypted-stream pipe.

The downside: the crypto port is the riskiest line of code in the codebase. We pin it to **test vectors generated against the original deemix-js** (`internal/deemix/crypto/crypto_test.go`) so any drift surfaces as a test failure, not a corrupted FLAC three weeks later.

---

## 2. Spotify pipeline — `cmd/laya-spotify`

### 2.1 The librespot wrapper trick

This is the single most-context-dependent fact in the whole project. **`github.com/devgianlu/go-librespot` is designed as a Spotify Connect daemon, not a library.** It expects you to wire an `AudioOutput` backend (ALSA, PulseAudio, etc.) and let it run its own playback loop. We don't want playback — we want raw decoded PCM samples we can pipe through ffmpeg.

The workaround, in `internal/download/download.go`:

```go
// cmd/laya-spotify/main.go: build a player with no real output backend
p, err := player.NewPlayer(&player.Options{
    Log:         log,
    Spclient:    sess.Spclient(),
    AudioKey:    sess.AudioKey(),
    Events:      sess.Events(),
    CountryCode: &country,
    // AudioBackend left blank: never invoked because we never SetPrimaryStream.
})
```

Then, in `internal/download/download.go`:

```go
stream, err := m.player.NewStream(ctx, m.http, *spotID, requestedBR, 0)
// …
var src transcode.PCMReader = stream.Source
```

We **call only `NewStream`**, which sets up the entire decryption + codec stack and returns a `*player.Stream`. Its `Source` field is an `AudioSource` that exposes `Read([]float32)` yielding decoded float32 PCM at 44.1 kHz stereo. We never call `Player.SetPrimaryStream(...)`, so the player's playback goroutine stays idle and the output backend is never invoked.

If you change `go-librespot` to a version where `NewStream` is gone or has different semantics, this whole flow breaks. Pin the dep version and watch their release notes.

### 2.2 Two tokens, one session — the rate-limit problem

Spotify exposes two HTTP surfaces relevant to us:

| Surface | Example | Token source | Rate limit |
|---|---|---|---|
| `api.spotify.com/v1/*` | tracks, albums, playlists, search | OAuth from **your own** Spotify Dev App | per-app quota you control |
| `spclient.wg.spotify.com/color-lyrics/*` | timed lyrics JSON | the librespot session's internal token | **global**, shared across every go-librespot user |

The lyrics endpoint is the painful one. Its token is shared by everyone using `go-librespot`, so during heavy use you hit 429s constantly. There is no flag to fix it server-side. The architecture answer is the **lyrics chain** (see §4).

`internal/webapi/webapi.go` is the `/v1/*` client. It holds both a `*session.Session` (used only as the librespot handle for internal endpoints like lyrics — but lyrics now lives in `internal/lyrics`) and a `*webauth.Client` (our OAuth-2 PKCE client against the user's own dev app). Retries on 429 are baked in:

```go
// internal/webapi/webapi.go: get() retries with Retry-After backoff
if resp.StatusCode == 429 {
    wait := parseRetryAfter(resp.Header.Get("Retry-After"))
    // sleep, retry, up to maxAttempts=5
}
```

### 2.3 Auth: PKCE + persistent device_id

Spotify killed user/password login in 2024. We use OAuth PKCE through go-librespot's `session.InteractiveCredentials`, which spawns a localhost HTTP server, prints a Spotify URL for the user to open, and writes the resulting credentials blob to disk. From `internal/auth/auth.go`:

```go
if stored != nil {
    sopts.Credentials = session.StoredCredentials{
        Username: stored.Username,
        Data:     stored.Data,
    }
} else {
    sopts.Credentials = session.InteractiveCredentials{
        CallbackPort: opts.CallbackPort,
    }
}
```

The `device_id` is generated **once** (40-char hex from `crypto/rand`) and persisted alongside the credentials blob. If you rotate it, Spotify invalidates the session and forces re-auth. This bit is undocumented; if you find sessions mysteriously dying, the first thing to check is whether something is regenerating `device_id` between runs.

### 2.4 Per-track flow

The per-track pipeline lives in `internal/download/download.go`, function `trackInner`:

1. `api.Track(ctx, id)` — Web API metadata (title, artist, cover URLs, duration).
2. `librespot.SpotifyIdFromBase62(...)` — Spotify IDs are base62; the library wants its own typed wrapper.
3. `player.NewStream(...)` — opens the encrypted stream, returns float32 PCM source.
4. `warnOnDowngrade(t, stream, requestedBR)` — log if Spotify silently downgraded format/bitrate (Free accounts can't get 320 kbps Vorbis, FLAC is Hi-Fi-only).
5. Optionally wrap source in `transcode.NewRealtimeReader` (paces reads to playback speed; reduces ban risk).
6. `transcode.EncodeFromPCM(ctx, src, encOpts)` — ffmpeg subprocess; PCM → tagged audio file.
7. Lyrics via `mgr.opts.Lyrics.Get(ctx, q)` (lyrics chain — see §4).
8. `archive.Add(...)` — append to TSV history so future runs can `-skip-archive`.

### 2.5 Loud-on-downgrade

A contract we keep strict: **whenever Spotify gives us something different from what the user asked for, we warn — never silently**. Implemented in `Manager.warnOnDowngrade`:

```go
// internal/download/download.go
if gotKb > 0 && gotKb < requestedKb {
    m.opts.Log.Warnf(
        "bitrate downgrade: requested %d kbps, server returned %d kbps for %q "+
            "(free accounts cap at 160 kbps; upgrade to Premium for 320 kbps)",
        requestedKb, gotKb, t.Name,
    )
}
```

If you add another transcode target, preserve this. Silent fallback is what made the Python project frustrating to debug.

---

## 3. Deezer pipeline — `cmd/laya-deezer`

Deezer's protocol is older and weirder than Spotify's, but better-documented in the community (deemix-js source is the canonical reference). The three endpoint families:

| Surface | Auth | Purpose |
|---|---|---|
| `api.deezer.com/*` | None | Public read: search, album, playlist metadata. |
| `www.deezer.com/ajax/gw-light.php` | ARL cookie | "Gateway" RPC: per-track tokens + MD5_ORIGIN + media_version needed to stream. |
| `media.deezer.com/v1/get_url` | License token (obtained via gateway) | Modern: returns a signed CDN URL for `(track_token, format)`. |

The CDN itself sits at `e-cdns-proxy-{a-f0-9}.dzcdn.net`. The URL path component is **AES-128-ECB-encrypted** for legacy URLs, or returned verbatim by the modern media service. Either way, the bytes you GET back are **Blowfish-CBC-encrypted** with a per-track key.

### 3.1 ARL cookie — what it is, why we use it

An ARL ("Authentication Resource Locator") is a 192-character hex blob Deezer sets as a cookie when you log in on the web. It functions as a long-lived session: paste it into any HTTP client with the right `Cookie: arl=…` header and Deezer treats you as that logged-in user.

We do **not** support email+password → ARL handshake. The legacy `deemix-js` does this via an MD5 + CLIENT_ID/SECRET dance against an internal endpoint. Deezer has tightened that path in recent years and it's a maintenance burden for a feature most users won't hit. The user reads their own ARL out of browser DevTools and pastes it.

`internal/deemix/creds/creds.go` persists it as `{"arl": "..."}` at `~/.config/deemix/arl.json`, chmod 600.

### 3.2 Gateway client — `internal/deemix/api/gateway.go`

Every gateway call POSTs to `https://www.deezer.com/ajax/gw-light.php` with these query params:

```
method=<rpc name>
input=3
api_version=1.0
api_token=<checkForm or "null" on first call>
```

…and a JSON body that varies per method. The trick: **the first call must use `api_token=null`** (literal string) and method `deezer.getUserData`. Its response contains a `checkForm` CSRF token. Subsequent calls use that token. We do this in `Gateway.Login`:

```go
// internal/deemix/api/gateway.go
if err := g.call(ctx, "deezer.getUserData", "null", nil, &resp); err != nil {
    return nil, fmt.Errorf("getUserData: %w", err)
}
// ...
g.apiToken = u.CheckForm   // used for every subsequent call
```

The same response also yields:

- `license_token` — needed for the modern media-service call (§3.4).
- `web_hq` / `web_lossless` flags — tell us whether the user can actually receive 320 kbps MP3 / FLAC. We use these to issue early warnings instead of waiting for a 403.

Important undocumented quirk: **the gateway returns fields as `json.Number` or string interchangeably**. `FILESIZE_FLAC` might be `0` (int) or `"0"` (string) depending on which method you called. `gwTrack.UnmarshalJSON` handles both by decoding into `map[string]json.RawMessage` first, then converting per-field. Don't simplify it — you'll regress on certain endpoints.

### 3.3 Stream URL resolution — two paths

For a single track download, we want a CDN URL. Two strategies, tried in order in `internal/deemix/download/download.go::resolveStream`:

**Modern (preferred)** — `MediaService.ResolveStreamURL`:

```go
// internal/deemix/api/media.go
body, err := json.Marshal(map[string]any{
    "license_token": licenseToken,
    "media": []map[string]any{{
        "type": "FULL",
        "formats": []map[string]string{{"cipher": "BF_CBC_STRIPE", "format": string(format)}},
    }},
    "track_tokens": []string{trackToken},
})
```

POST to `https://media.deezer.com/v1/get_url`. Response gives `data[0].media[0].sources[0].url`, which is a CDN URL for the requested format. The stream returned is still BF_CBC_STRIPE-encrypted — the cipher name describes what comes back on the wire.

**Legacy fallback** — `LegacyCryptedURL`:

If the media service returns "format unavailable" (or `license_token` is empty for unauthenticated tests), we fall back to the legacy "feeling lucky" formula:

```go
// internal/deemix/api/media.go
encPath, err := dcrypto.EncryptStreamPath(track.ID, track.MD5Origin, track.MediaVersion, string(format))
// returns "https://e-cdns-proxy-<md5[0]>.dzcdn.net/mobile/1/<encPath>"
```

The encrypted path is AES-128-ECB of a structured plaintext. **Both URLs return the same on-wire encryption format** (BF_CBC_STRIPE) — only the path construction differs.

### 3.4 The crypto port — `internal/deemix/crypto/`

This is the highest-risk code. Two ciphers, both used with **no padding**:

**AES-128-ECB** with hardcoded key `jo6aey6haid2Teih`. Obfuscates the URL path. From `crypto.go::EncryptStreamPath`:

1. `urlPart = md5+"¤"+format+"¤"+sngID+"¤"+mediaVersion`
2. `md5val = md5(urlPart)` *(as JS-binary bytes, see below)*
3. `step2 = md5val+"¤"+urlPart+"¤"`
4. Pad with `.` until length (in JS char units) is multiple of 16
5. AES-ECB encrypt, hex-encode lowercase

The non-obvious bit is **JS-binary semantics**. The original deemix-js does `Buffer.from(str, 'binary')`, which writes one byte per UTF-16 code unit (low 8 bits). That means the `¤` character (U+00A4) becomes byte `0xA4`, **not** the two UTF-8 bytes `0xC2 0xA4` you'd get from `[]byte(str)` in Go. We mirror that explicitly:

```go
// internal/deemix/crypto/crypto.go
func jsBinary(s string) []byte {
    var out []byte
    for _, r := range s {
        if r > 0xFFFF {
            // surrogate pair: two UTF-16 code units, each contributes a byte
            …
        } else {
            out = append(out, byte(r&0xFF))
        }
    }
    return out
}
```

Same trick for the MD5 input. If you change either to `[]byte(s)`, every URL we generate will 403.

**Blowfish-CBC** with IV `[0,1,2,3,4,5,6,7]`. Decrypts the stream. The per-track Blowfish key derives from md5(trackID):

```go
// crypto.go: BlowfishKey
idMd5 := MD5Hex(trackID) // 32 hex chars
for i := 0; i < 16; i++ {
    key[i] = idMd5[i] ^ idMd5[i+16] ^ blowfishKeySecret[i]  // SECRET = "g4el58wc0zvf9na1"
}
```

The XOR is over the **hex characters** of the md5 string, not the raw 16 digest bytes. (We are reproducing deemix-js bug-for-bug.)

**The "1-of-3" stream layout** is the most important wire-format detail. The CDN does not encrypt every byte — to keep CPU cost down, it encrypts the **first 2048 bytes of every 6144-byte slab** and passes the remaining 4096 through in plaintext. `crypto.StreamReader.fill` implements this:

```go
// crypto/stream.go
for len(r.in) >= slabSize { // slabSize = 2048 * 3
    dec, _ := DecryptBlowfishBlock(r.in[:2048], r.key)
    r.out = append(r.out, dec...)
    r.out = append(r.out, r.in[2048:slabSize]...)  // pass-through
    r.in = r.in[slabSize:]
}
```

`crypto_test.go` pins this against vectors from the JS reference. If you ever see corrupted output, run those tests first.

### 3.5 Per-track flow — `internal/deemix/download/download.go::trackInner`

1. `gw.GetTrackWithFallback(ctx, id)` — gateway metadata + tokens. The "fallback" variant lets Deezer transparently substitute a re-uploaded track when the primary is geo-locked.
2. `resolveStream(...)` — walks the quality ladder (FLAC → MP3_320 → MP3_128 → MP3_64) starting at the requested format, returns the first hit. Warns loud on downgrade.
3. `http.Get(url)` — pulls the encrypted stream.
4. `crypto.NewStreamReader(resp.Body, bfKey)` — wraps the response body, decrypting on read.
5. Optional `transcode.NewRealtimeByteReader(src, bitrateKbps)` for real-time mode.
6. `transcode.EncodeFromEncoded(ctx, src, srcFmt, encOpts)` — ffmpeg subprocess. If source format == target format, ffmpeg uses `-c:a copy` and just remuxes + tags (no quality loss). Different formats trigger re-encode.

### 3.6 The "1-of-3" subtlety: encoding choice

When the user requests FLAC and Deezer serves FLAC, we feed already-encoded FLAC bytes into ffmpeg via stdin. ffmpeg with `-c:a copy` becomes a tagger, not an encoder. **No CPU spent re-encoding, no precision lost.** That's why we split `transcode.Encode` into two flavors:

- `EncodeFromPCM` — Spotify path: float32 samples come out of go-librespot's decoder, ffmpeg must encode them.
- `EncodeFromEncoded` — Deezer path: bytes come off the wire already encoded, ffmpeg can remux.

```go
// internal/transcode/transcode.go: choose codec based on srcFmt vs target
if codecMatchesSource(opts.Format, srcFmt) {
    args = append(args, "-c:a", "copy")
} else {
    codec, extra := codecArgs(opts.Format, opts.BitrateKb)
    args = append(args, codec...)
    args = append(args, extra...)
}
```

---

## 4. The lyrics chain — `internal/lyrics`

The user-visible problem: **the Spotify lyrics endpoint rate-limits aggressively, on a shared-token basis.** Hitting it twice a minute on a batch download is enough to get blackholed for 5–60 minutes.

The fix is structural: pluggable providers, ordered, with a disk cache that decouples future runs from upstream availability.

### 4.1 Provider interface

```go
// internal/lyrics/provider.go
type Provider interface {
    Get(ctx context.Context, q Query) (*Lyrics, error)
}
```

Three sentinel errors carry control-flow meaning:

- `ErrNotFound` — provider doesn't have the track. Chain moves on.
- `ErrRateLimited` — upstream throttled. Chain moves on, logs warning.
- Any other error — logged, chain moves on (lyrics are always optional; we never abort a download for them).

### 4.2 Chain

`internal/lyrics/chain.go`:

```go
type Chain struct {
    Steps []Step
    Log   librespot.Logger
}

func (c *Chain) Get(ctx context.Context, q Query) (*Lyrics, error) {
    for _, step := range c.Steps {
        // …try step.Provider, fall through on ErrNotFound/ErrRateLimited
    }
    return nil, nil
}
```

Both CLIs build their own chain:

- `cmd/laya-spotify/main.go::buildLyricsChain` — `Spotify → CachedLRCLIB`
- `cmd/laya-deezer/main.go::buildLyricsChain` — `Deezer → CachedLRCLIB`

The order is service-first because the source has the highest-quality timed lyrics for its own catalog. LRCLIB is the backstop.

### 4.3 LRCLIB

`https://lrclib.net/api/get` is a free, no-auth, community lyrics DB. Query parameters are textual metadata (title, artist, album, duration in seconds). They politely ask for a descriptive `User-Agent` (see `internal/lyrics/lrclib.go`). LRCLIB serves both plain and LRC-timed lyrics; we parse the LRC stamps into the same `Line{StartTimeMs, Words}` shape Spotify returns.

### 4.4 Cache

`internal/lyrics/cache.go` is an on-disk LRU bounded at 1000 entries. Layout:

```
<cache_dir>/index.json     ─ {Order: ["key1", "key2", ...], Entries: {key1: {File, FetchedAt}}}
<cache_dir>/<key>.json     ─ one file per cached Lyrics
```

We cache **only LRCLIB hits**, not Spotify. Reasoning: Spotify's token rotates often enough that the per-trackID cacheability is suspect, and the on-wire response volume is small, so the round-trip savings don't justify disk pressure.

The key is a SHA1 of normalized `title|artist|album|duration`, not a service-specific ID. **This means the same song downloaded via Spotify *and* later via Deezer shares a cache entry.** Intentional.

### 4.5 Serve-mode considers it differently

In `internal/serve/spotify.go::handleDownload`, lyrics use **only LRCLIB**, never Spotify:

```go
Lyrics: lyrics.NewLRCLIB(h.Log),
```

Cloud-run-style multi-tenant access shares its IP among many users. A shared IP burning Spotify's per-session lyrics token hits the 429 wall much faster than a single CLI user. So serve mode skips the Spotify provider entirely.

---

## 5. Shared infrastructure

### 5.1 `internal/transcode` — the ffmpeg bridge

ffmpeg is launched once per track, fed via stdin, and produces the output file in one pass. Two entry points, same machinery underneath:

`EncodeFromPCM` (Spotify):

```go
args := []string{
    "-hide_banner", "-loglevel", "error", "-y",
    "-f", "f32le", "-ar", "44100", "-ac", "2",
    "-i", "pipe:0",
    ...
}
```

`pumpPCM` then converts `[]float32` from the librespot source into little-endian bytes (`math.Float32bits`) and streams them.

`EncodeFromEncoded` (Deezer):

```go
args := []string{"-hide_banner", "-loglevel", "error", "-y"}
if srcFmt != SourceUnknown {
    args = append(args, "-f", string(srcFmt))
}
args = append(args, "-i", "pipe:0")
```

Then `io.Copy(stdin, src)`. ffmpeg autodetects (or is told) the input codec and either re-encodes or remuxes.

**Why ffmpeg and not pure Go?** Two reasons. (a) Container-level tag embedding (MP3 ID3v2, MP4 atoms, FLAC METADATA_BLOCK_PICTURE) is a long tail of bugs. ffmpeg has had a decade of fixes for those. (b) The Vorbis/Opus encoder ecosystem in pure Go is sparse and cgo-heavy already. We'd be importing a C lib anyway; might as well import the most complete one.

**Why no pipe out?** We tried earlier — `os.Pipe` between ffmpeg's `-` stdout and an `io.Writer`. Container formats like MP4 need to seek back to the start of the file to write the moov atom, which doesn't work over a pipe. Tempfile + read is the only universal approach.

### 5.2 `internal/transcode/throttle.go` — real-time pacing

Two reader wrappers that sleep after each `Read` to match a target byte rate:

- `RealtimeReader` — for PCM streams. Tracks samples and uses `SampleRate * Channels` to derive expected time.
- `RealtimeByteReader` — for already-encoded byte streams. Uses `bitrateKbps * 125` (= bytes/sec).

This is the anti-ban feature from the old Python Zotify. By pacing reads to playback speed, our HTTP traffic profile looks like a real client streaming a song. The trade-off is obvious: a 3-minute track takes 3 minutes. Default ON for Spotify (its bans are nastier), OFF for Deezer (less aggressive enforcement, users typically want fast downloads).

### 5.3 `internal/archive` — duplicate detection

A simple TSV of `<track_id>\t<artist>\t<title>\t<path>`. Both CLIs append-and-check. If `-skip-archive` is on, we read the whole file at startup, build a set of IDs, and skip tracks already there. Cheap and human-readable.

### 5.4 `internal/logx` — the logging contract

```go
// internal/logx/logx.go
func OpenLogFileFor(app string) (*os.File, string, error)
```

Each binary owns a log file at `<user-config-dir>/<app>/<app>.log`. CLIs route logs to **both** stderr and the log file via `io.MultiWriter`. The TUI mode (Spotify CLI only) routes logs **only** to the file — writing to stderr while Bubble Tea owns the alt-screen scrambles the rendering.

`ffmpeg`'s stderr is piped into the same file via `transcode.Options.StderrSink`. If you ever see "ffmpeg: …" lines mixed into download output, that's where they come from.

---

## 6. Serve mode — `internal/serve`

Both binaries grow a `serve` subcommand that runs as an HTTP API for the web app. The web app at `music.ohmysajni.com` calls these.

### 6.1 Subcommand routing trick

Stdlib `flag` is single-`FlagSet`. We hard-fork on `os.Args[1]`:

```go
// cmd/laya-spotify/main.go
if len(os.Args) > 1 && os.Args[1] == "serve" {
    os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
    if err := runServe(); err != nil { ... }
    return
}
```

`runServe` lives in `cmd/laya-spotify/serve.go` / `cmd/laya-deezer/serve.go`. It has its own `flag` setup. The trick is fragile but contained.

### 6.2 Stateless per-request auth

The server holds **no per-user state**. Every request carries the credentials in headers:

| Header | Spotify side | Deemix side |
|---|---|---|
| `X-Spotify-Username` | opaque username | — |
| `X-Spotify-Creds` | base64(`credentials.json` `data` blob) | — |
| `X-Spotify-Device-ID` | 40-char hex from `credentials.json` | — |
| `X-Spotify-Client-ID` | user's Dev App client id | — |
| `X-Deemix-ARL` | — | the ARL cookie |

The web app stores these in `localStorage` and ships them on every call. The server reads, decodes, builds a librespot session via `auth.LoginFromBlob` (Spotify) or a `*api.Gateway` (Deemix), serves the request, and **never persists anything**.

The cost: a fresh librespot session per request is expensive. The first call after cold-start can take 2–5 seconds. A future optimization is a hashed-creds session cache with idle eviction; the plan mentions it. For now we accept the cost.

### 6.3 Why direct streaming and not GCS

The web app downloads single tracks at a time via `POST /api/{spotify|deemix}/download`. The handler:

1. Builds the session.
2. Calls the same `download.Manager.Track` the CLI calls, with `OutputDir` set to a `os.MkdirTemp` directory.
3. After the manager returns, locates the produced file and streams it via `http.ServeContent`.
4. `defer os.RemoveAll(tmpDir)` cleans up.

For multi-track downloads, the web app fires N sequential requests. No server-side queue, no zip, no GCS bucket — the browser does the queueing. Simpler, fits the "stateless" goal.

### 6.4 CORS

```go
// internal/serve/common.go
w.Header().Set("Access-Control-Allow-Origin", origin)
```

`origin` from `LAYA_WEB_ORIGIN` env var, defaults `*` for local dev. Set it to `https://music.ohmysajni.com` in production.

---

## 7. Web app — `apps/web/`

Vite + React 19 + TypeScript + Tailwind 4. Three routes:

- `/` — search.
- `/settings` — credentials + preferences.
- (`/queue` is in the plan, not yet implemented.)

### 7.1 Credential model — pure localStorage

```ts
// apps/web/src/lib/creds.ts
const KEY_SPOTIFY = 'laya.spotify_creds'
const KEY_DEEMIX_ARL = 'laya.deemix_arl'
const KEY_PREFS = 'laya.prefs'
```

No backend session, no Supabase, no cookies. The browser is the source of truth. Same trust model as the CLI on the user's machine. The user pastes `credentials.json` once on the Settings page; from then on, every API call attaches the headers.

The decision rejected hosted OAuth flow (which the plan originally specified) because the user explicitly chose "all client-side, no DB". So Spotify auth happens **locally** with `./bin/laya-spotify` first; the user copies the resulting `credentials.json` JSON content into the web Settings textarea.

### 7.2 Component layout

`App.tsx` is the chrome — header with brand-color indicators (`bg-spotify` = `#1DB954`, `bg-deezer` = `#A238FF`). Two routes render in the outlet.

`Search.tsx`:
- Two tabs with brand-color underline.
- Search hits `/api/{service}/search` via `apps/web/src/lib/api.ts`.
- Results parsed by `parseSpotify` / `parseDeezer` into a unified `Track` shape.
- Format picker per row → `downloadSpotify` / `downloadDeemix` triggers the POST, blob saved via dynamically-created `<a download>`.

`Settings.tsx`:
- Spotify section: paste JSON.
- Deezer section: paste ARL.
- Prefs section: format, bitrate, real-time toggles, lyrics toggle.

### 7.3 Why Vite over Next.js

The web app is purely client-side: it talks to the two Cloud Run services for any data, and stores creds in `localStorage`. There is no SSR data, no API route on the web origin, and no need for Next's image/router/font handling. Vite has the smallest dev loop and the simplest deploy story (static `dist/`).

---

## 8. Running it locally

You need: Go 1.26+, ffmpeg, Node 24+, and these C libs on Linux: `libogg-dev libvorbis-dev libflac-dev libmpg123-dev libasound2-dev` (Debian/Ubuntu names; equivalents elsewhere). The Go build uses cgo for the Vorbis, FLAC and MP3 decoders.

### 8.1 Build the CLIs

```sh
cd /home/snehilshah/myCodes/laya/laya-api
make build
# or:
go build -o ./bin/laya-spotify ./cmd/laya-spotify
go build -o ./bin/laya-deezer ./cmd/laya-deezer
```

First build is slow (cgo + librespot's proto code). Subsequent builds are fast.

### 8.2 Use the Spotify CLI directly (optional — verify it works)

```sh
./bin/laya-spotify -h
# First time: opens browser for OAuth. credentials.json saved to ~/.config/laya/.
./bin/laya-spotify https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT
```

If lyrics 429 still surfaces, check `~/.config/laya/laya.log` — you should see lines like `spotify lyrics rate-limited; falling through` followed by `lrclib …` hits, and on second run, no LRCLIB network call for cache hits.

### 8.3 Use the Deezer CLI directly (optional)

Get your ARL: log in at deezer.com, open DevTools → Application → Cookies → www.deezer.com → copy the `arl` value.

```sh
./bin/laya-deezer -arl <YOUR_ARL> https://www.deezer.com/track/3135556
# subsequent runs:
./bin/laya-deezer https://www.deezer.com/track/...
```

ARL stored at `~/.config/laya/arl.json` (chmod 600).

### 8.4 Run serve mode + web together

You'll need three terminals.

**Terminal A — Spotify HTTP API:**

```sh
./bin/laya-spotify serve -addr :8080
# logs to ~/.config/laya/laya.log
```

Health check from another shell:

```sh
curl -fsS http://localhost:8080/api/health
# {"status":"ok"}
```

**Terminal B — Deezer HTTP API:**

```sh
./bin/laya-deezer serve -addr :8081
```

**Terminal C — web dev server:**

```sh
# from the repo root
pnpm install    # first time only
pnpm dev:web
```

Or skip all three terminals: `make start` from the repo root runs everything.

Vite serves on `http://localhost:5173`. Its dev proxy (configured in `apps/web/vite.config.ts`) forwards `/api/spotify/*` → `:8080` and `/api/deemix/*` → `:8081`, so the web app's relative URLs work without CORS gymnastics.

### 8.5 First-run wiring in the browser

1. Open `http://localhost:5173`.
2. Go to **Settings**.
3. **Spotify**:
   - You need a `credentials.json`. Run `./bin/laya-spotify` locally once if you haven't (step 8.2). It creates `~/.config/laya/credentials.json` with this shape:
     ```json
     {"username":"…","data":"<base64>","device_id":"<40hex>"}
     ```
   - You also need your Spotify Developer App **Client ID** (32-hex). Create one at `developer.spotify.com/dashboard` if you don't have it. Add redirect `http://127.0.0.1:8888/login` (or whatever `-callback-port` you used).
   - Paste a single JSON object combining all four fields into the Settings textarea:
     ```json
     {
       "username": "…from credentials.json",
       "data_b64": "…from credentials.json data field",
       "device_id": "…from credentials.json",
       "client_id": "…your dev app id"
     }
     ```
   - Click **Save**. The green Spotify indicator in the header turns on.
4. **Deezer**: paste your ARL. Purple indicator turns on.
5. Go to **Search**. Pick a tab. Search. Click **Download ▾** on a result, pick a format. The file lands in your browser's default downloads folder.

### 8.6 Common local-run gotchas

- **`ffmpeg cannot encode …`** — your ffmpeg lacks `libvorbis` / `libmp3lame` / etc. Install a fuller build (Debian: `apt install ffmpeg`; macOS: `brew install ffmpeg`) or use `-format flac` (always available).
- **Spotify 401 after first run** — token expired between Web API calls. Restart the CLI. If it persists, run `./bin/laya-spotify -logout` and re-auth.
- **Deezer empty search results but `total > 0`** — known upstream quirk on certain queries. Try refining the query (artist+title) or hitting `api.deezer.com/search?q=…` directly to confirm it's not us.
- **`laya-spotify serve` returns 401 on every call** — the web app isn't sending the four `X-Spotify-*` headers. Open DevTools → Network → check the request headers. Usually means localStorage hasn't been populated by Settings yet.
- **Browser blocks `Content-Disposition` filename** — Chrome has been known to strip non-ASCII filenames; we let the response set it but if your track title has emoji, it might save as `track`. Cosmetic.

---

## 9. Where the gaps are (so you're not surprised)

- **No WebSocket progress.** The plan called for one; we shipped without it. Browsers show native progress while the response body streams, which covers most use cases. If you want a queue UI with per-track percent, this is the next thing to build (`/api/{service}/download/progress?job_id=…`).
- **No hosted Spotify OAuth.** `auth.LoginFromBlob` exists for serve mode but the OAuth start-and-callback flow against `accounts.spotify.com` isn't implemented. The user authenticates locally and uploads the resulting blob. Implementing hosted OAuth requires manually constructing the `StoredCredentials` from a PKCE exchange — go-librespot doesn't expose that path cleanly. Treat it as v2 work.
- **Spotify Connect / MPRIS / podcasts** are intentionally out of scope.
- **Album/playlist downloads via web** fire N independent HTTP requests. No zip, no server-side queue. The plan accepts this.
- **`/queue` route** is sketched in the plan but not built. The current Settings + Search are MVP.

---

## 10. The mental model

For each track:

```
URL
 ├─ Spotify: spotifyurl.Parse → librespot session opens encrypted stream
 │           → AudioSource yields float32 PCM
 │           → transcode.EncodeFromPCM (ffmpeg encode + tag)
 │           → lyrics chain (Spotify → LRCLIB → cache)
 │           → archive.Add
 │
 └─ Deezer:  deezerurl.Parse → gateway login + getTrackWithFallback
             → media service (or legacy crypted URL) → encrypted bytes
             → crypto.StreamReader (Blowfish-CBC 1-of-3 decrypt)
             → transcode.EncodeFromEncoded (ffmpeg remux + tag, or re-encode)
             → lyrics chain (Deezer → LRCLIB → cache)
             → archive.Add
```

CLI mode calls this directly. Serve mode calls the same thing inside an HTTP handler with `os.MkdirTemp` as `OutputDir`, then `http.ServeContent` streams the result back. The web app is a thin client over those HTTP handlers, with all credentials in `localStorage`.

That's the whole machine.
