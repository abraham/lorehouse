#!/usr/bin/env bash
# Runs Lorehouse for development, natively:
#   - Vite with hot reload on http://localhost:5173 (the URL to open);
#   - the Go server on 127.0.0.1:8080, rebuilt and restarted when Go files change;
#   - the fake OIDC provider on 127.0.0.1:8082 (sign in as ada, an admin, or bob);
#   - kiwix-serve and kiwix-manage: native ones on PATH, else the pinned
#     kiwix-tools image through Docker (dev/kiwix/);
#   - the knots ZIM (13 MB), downloaded on the first run.
# Data lives in .cache/dev; delete it to start over. Every setting below can be
# overridden from the environment. Ctrl-C stops everything.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
bin=$root/.cache/bin
idp_addr=127.0.0.1:8082 # not e2e.sh's 18081, so both can run at once

export DATA_DIR=${DATA_DIR:-$root/.cache/dev}
export PUBLIC_URL=${PUBLIC_URL:-http://localhost:5173}
export TRUSTED_PROXIES=${TRUSTED_PROXIES:-127.0.0.1}
export LISTEN_ADDR=${LISTEN_ADDR:-127.0.0.1:8080}
export METRICS_ADDR=${METRICS_ADDR:-127.0.0.1:9090}
export LOG_LEVEL=${LOG_LEVEL:-debug}
export CONFIG_FILE=${CONFIG_FILE:-$root/dev/config.yaml}
export OIDC_ISSUER_URL=${OIDC_ISSUER_URL-http://$idp_addr} # set it empty to run without sign-in
if [ "$OIDC_ISSUER_URL" = "http://$idp_addr" ]; then
  export OIDC_CLIENT_ID=lorehouse OIDC_CLIENT_SECRET=test-secret
fi

if [ -z "${KIWIX_SERVE:-}" ]; then
  if command -v kiwix-serve >/dev/null && command -v kiwix-manage >/dev/null; then
    export KIWIX_SERVE=kiwix-serve KIWIX_MANAGE=kiwix-manage
  else
    export KIWIX_SERVE=$root/dev/kiwix/kiwix-serve KIWIX_MANAGE=$root/dev/kiwix/kiwix-manage
    echo "dev: no native kiwix-tools on PATH; using the kiwix-tools image through Docker"
    docker pull -q "$("$root/dev/kiwix/image")" >/dev/null
  fi
fi

zim=wikipedia_en_knots_maxi_2026-10
mkdir -p "$DATA_DIR/zim" "$root/.cache/zim" "$bin"
if [ ! -f "$root/.cache/zim/$zim.zim" ]; then
  echo "dev: downloading $zim.zim (13 MB)"
  curl -fsSL --retry 3 -o "$root/.cache/zim/$zim.zim.part" "https://download.kiwix.org/zim/wikipedia/$zim.zim"
  mv "$root/.cache/zim/$zim.zim.part" "$root/.cache/zim/$zim.zim"
fi
# Seed the library once; after that it's the updater's (and yours).
if [ -z "$(find "$DATA_DIR/zim" -name '*.zim' -print -quit)" ]; then
  cp "$root/.cache/zim/$zim.zim" "$DATA_DIR/zim/"
fi

pids=()
server=
cleanup() {
  status=$?
  trap - EXIT INT TERM
  set +e # Ctrl-C reaches the whole process group, so some are gone already
  [ -n "$server" ] && kill "$server" 2>/dev/null
  [ ${#pids[@]} -gt 0 ] && kill "${pids[@]}" 2>/dev/null
  wait 2>/dev/null
  docker rm -f lorehouse-dev-kiwix-serve >/dev/null 2>&1
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if [ "$OIDC_ISSUER_URL" = "http://$idp_addr" ]; then
  go build -o "$bin/fakeoidc" ./internal/auth/authtest/fakeoidc
  "$bin/fakeoidc" -addr "$idp_addr" -issuer "$OIDC_ISSUER_URL" &
  pids+=($!)
fi

[ -d web/node_modules ] || npm --prefix web ci
npm --prefix web start &
pids+=($!)

# The Go server: rebuilt when a Go source, embedded file or go.mod changes
# (edited, added or deleted), and restarted only if the build succeeds.
stamp=$bin/.lorehouse-built
sources() {
  find cmd internal go.mod go.sum -type f ! -name '*_test.go' ! -path '*/testdata/*' ! -path 'internal/ui/dist/*' "$@"
}
files=
build() {
  touch "$stamp"
  files=$(sources | LC_ALL=C sort)
  echo "dev: building the server"
  go build -o "$bin/lorehouse.next" ./cmd/lorehouse && mv "$bin/lorehouse.next" "$bin/lorehouse"
}
start() {
  "$bin/lorehouse" serve &
  server=$!
}
stop() {
  if [ -n "$server" ]; then
    kill "$server" 2>/dev/null || true
    wait "$server" 2>/dev/null || true
    server=
  fi
}
changed() {
  [ -n "$(sources -newer "$stamp" -print -quit)" ] || [ "$(sources | LC_ALL=C sort)" != "$files" ]
}

build
start
if [ "$OIDC_ISSUER_URL" = "http://$idp_addr" ]; then
  echo "dev: open $PUBLIC_URL and sign in as ada (admin) or bob; Ctrl-C stops everything"
else
  echo "dev: open $PUBLIC_URL; Ctrl-C stops everything"
fi
while sleep 1; do
  if changed; then
    if build; then
      stop
      start
    else
      echo "dev: the build failed; the last server keeps running"
    fi
  elif [ -n "$server" ] && ! kill -0 "$server" 2>/dev/null; then
    wait "$server" 2>/dev/null || true
    server=
    echo "dev: the server exited; save a Go file to rebuild and start it again"
  fi
done
