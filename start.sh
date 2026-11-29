#!/usr/bin/env bash
# Laya one-command launcher.
# Starts: laya-spotify serve (8080), laya-deezer serve (8081), web dev server (5173).
# Ctrl-C stops all three.

set -u
ROOT="$(cd "$(dirname "$0")" && pwd)"
API="$ROOT/services/api"
BIN="$API/bin"

SPOTIFY_PORT="${SPOTIFY_PORT:-${ZOTIFY_PORT:-8080}}"
DEEZER_PORT="${DEEZER_PORT:-${DEEMIX_PORT:-8081}}"
WEB_PORT="${WEB_PORT:-5173}"
export SPOTIFY_PORT DEEZER_PORT

LOG_DIR="${LOG_DIR:-$ROOT/.run}"
mkdir -p "$LOG_DIR"

red()    { printf '\033[31m%s\033[0m\n' "$*"; }
green()  { printf '\033[32m%s\033[0m\n' "$*"; }
cyan()   { printf '\033[36m%s\033[0m\n' "$*"; }
yellow() { printf '\033[33m%s\033[0m\n' "$*"; }

PIDS=""
cleanup() {
  echo
  yellow "[laya] shutting down..."
  trap - EXIT INT TERM
  for pid in $PIDS; do
    kill "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
  exit 0
}
trap cleanup INT TERM EXIT

# ---- prerequisites ----
need() { command -v "$1" >/dev/null 2>&1 || { red "[laya] missing dependency: $1"; exit 1; }; }
need go
need pnpm
need ffmpeg

# ---- build binaries (if missing or Go sources newer) ----
build_if_stale() {
  local bin=$1
  if [[ ! -x "$BIN/$bin" ]] || find "$API/cmd" "$API/internal" "$API/go.mod" -newer "$BIN/$bin" -type f 2>/dev/null | grep -q .; then
    cyan "[build] $bin"
    make -s -C "$API" "${bin#laya-}" || { red "[build] $bin failed"; exit 1; }
  fi
}
build_if_stale laya-spotify
build_if_stale laya-deezer

# ---- web deps ----
if [[ ! -d "$ROOT/node_modules" || "$ROOT/pnpm-lock.yaml" -nt "$ROOT/node_modules/.modules.yaml" ]]; then
  cyan "[web] pnpm install"
  (cd "$ROOT" && pnpm install --frozen-lockfile) || { red "[web] pnpm install failed"; exit 1; }
fi

# ---- launch ----
cyan "[spotify] :$SPOTIFY_PORT (log: $LOG_DIR/spotify.log)"
"$BIN/laya-spotify" serve -addr ":$SPOTIFY_PORT" >"$LOG_DIR/spotify.log" 2>&1 &
PIDS="$PIDS $!"

cyan "[deezer]  :$DEEZER_PORT (log: $LOG_DIR/deezer.log)"
"$BIN/laya-deezer" serve -addr ":$DEEZER_PORT" >"$LOG_DIR/deezer.log" 2>&1 &
PIDS="$PIDS $!"

cyan "[web]     :$WEB_PORT (log: $LOG_DIR/web.log)"
(cd "$ROOT" && VITE_API_ROOT="" pnpm --filter laya-web dev --port "$WEB_PORT" --strictPort) >"$LOG_DIR/web.log" 2>&1 &
PIDS="$PIDS $!"

# Wait for each port to accept connections, then report.
wait_port() {
  local port=$1 name=$2 tries=60
  while (( tries-- > 0 )); do
    if (echo >"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
      green "[$name] ready on :$port"
      return 0
    fi
    sleep 0.5
  done
  red "[$name] failed to come up on :$port; check $LOG_DIR/$name.log"
  return 1
}

wait_port "$SPOTIFY_PORT" spotify
wait_port "$DEEZER_PORT"  deezer
wait_port "$WEB_PORT"     web

echo
green "[laya] all up. open http://localhost:$WEB_PORT"
echo "       logs:  $LOG_DIR/{spotify,deezer,web}.log"
echo "       Ctrl-C to stop everything"

wait
