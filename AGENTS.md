# AGENTS.md (repo root)

Laya is a monorepo containing:

- `apps/web/` holds the React + Vite web UI, the pnpm workspace package `laya-web`.
- `services/api/` holds the Go module containing two binaries, `laya-spotify` and `laya-deezer`. Read `services/api/AGENTS.md` before you edit Go code.

## Rules

- **Use pnpm only.** npm/npx are blocked on this machine. Run JS commands from the repo root, e.g. `pnpm install` and `pnpm --filter laya-web <script>`.
- Build Go code through `make -C services/api …`. The Makefile sets `PKG_CONFIG_PATH` for brew-installed cgo audio libs, and a plain `go build` fails without it.
- Binaries go to `services/api/bin/`, which is gitignored. Never commit binaries, ARLs, client IDs or `credentials.json`.
- Use `internal/appdir` for the config dir name and env vars. Call `appdir.Name` and `appdir.Getenv("X")` rather than hardcoding `"laya"` or `os.Getenv("LAYA_X")`.
- HTTP routes and headers still use the upstream names (`/api/deemix/*`, `X-Deemix-ARL`, `/api/spotify/*`), and the web client depends on them.

## Verify

```sh
make test          # go test ./... + web typecheck
make build
```

## Reference upstreams

- Deezer protocol: `bambanah/deemix`. A shallow clone may exist at `~/projects/laya-ref/deemix-bambanah`.
- Spotify: `devgianlu/go-librespot`.
