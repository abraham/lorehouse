#!/usr/bin/env bash
# Smoke-tests a built Lorehouse image with a tiny ZIM: startup, health,
# SPA, kiwix proxy allowlist and alias resolution, metrics, online backup and
# /licenses. The container runs as compose.yaml runs it: read-only, no capabilities.
# Usage: scripts/smoke.sh IMAGE   (ZIM_DIR caches the downloaded ZIM)
set -euo pipefail

image=${1:?usage: scripts/smoke.sh IMAGE}
zim=wikipedia_en_knots_maxi_2026-10
zim_dir=${ZIM_DIR:-$PWD/.cache/zim}
port=${SMOKE_PORT:-18080}
metrics_port=${SMOKE_METRICS_PORT:-19090}
name=lorehouse-smoke-$$
base=http://127.0.0.1:$port

mkdir -p "$zim_dir"
if [ ! -f "$zim_dir/$zim.zim" ]; then
  curl -fsSL --retry 3 -o "$zim_dir/$zim.zim.part" "https://download.kiwix.org/zim/wikipedia/$zim.zim"
  mv "$zim_dir/$zim.zim.part" "$zim_dir/$zim.zim"
fi

# A host directory for /data. The container runs as its owner, the way
# compose.yaml documents for bind mounts (`user:`): what Lorehouse writes
# there (0700 backups, the title index) stays readable and removable here.
data=$(mktemp -d "${TMPDIR:-/tmp}/lorehouse-smoke.XXXXXX")
mkdir -p "$data/zim"
cp "$zim_dir/$zim.zim" "$data/zim/"

cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    echo "--- container logs"
    docker logs "$name" 2>&1 | tail -50 || true
  fi
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf "$data"
  exit $status
}
trap cleanup EXIT

docker run -d --name "$name" --user "$(id -u):$(id -g)" \
  --read-only --tmpfs /tmp:size=64m --cap-drop ALL --security-opt no-new-privileges \
  -p "127.0.0.1:$port:8080" -p "127.0.0.1:$metrics_port:9090" \
  -e PUBLIC_URL="http://localhost:$port" -e TRUSTED_PROXIES=127.0.0.1/32 -e METRICS_ADDR=:9090 \
  -v "$data:/data" \
  --health-interval=2s --health-start-period=60s \
  "$image" >/dev/null

fail() {
  echo "FAIL: $*" >&2
  exit 1
}
pass() { echo "ok   $*"; }

# Search captured output (grep ... <<<"$out"), never `curl | grep -q`: grep -q
# exits at the first match, curl then fails to write the rest, and pipefail
# turns the match into a failure.

# expect STATUS PATH [HEADER_REGEX] [BODY_REGEX]
expect() {
  local want=$1 path=$2 header=${3:-} body=${4:-} out headers code
  out=$(mktemp)
  headers=$(curl -s -D - -o "$out" "$base$path")
  code=$(printf '%s' "$headers" | awk 'NR==1 { print $2 }')
  [ "$code" = "$want" ] || fail "$path: status $code, want $want"
  if [ -n "$header" ] && ! grep -qiE "$header" <<<"$headers"; then
    fail "$path: no header matching /$header/ in:"$'\n'"$headers"
  fi
  if [ -n "$body" ] && ! grep -qE "$body" "$out"; then
    fail "$path: body does not match /$body/"
  fi
  rm -f "$out"
  pass "$want $path"
}

for i in $(seq 1 60); do
  if curl -fs "$base/readyz" >/dev/null 2>&1; then break; fi
  [ "$i" = 60 ] && fail "not ready after 60s"
  sleep 1
done
pass "ready"

expect 200 /healthz '' '"ok"'
expect 200 / "content-security-policy: default-src 'self'" '<div id="app">'
expect 200 /wiki/wikipedia_en_knots_maxi/Bowline 'cache-control: no-cache'
index=$(curl -fs "$base/") || fail "/: no answer"
asset=$(grep -oE '/assets/[^"]+\.js' <<<"$index" | head -1) || true
[ -n "$asset" ] || fail "no JS asset referenced by index.html"
expect 200 "$asset" 'cache-control: public, max-age=31536000, immutable'
[ "$(curl -s -H 'Accept-Encoding: br' -o /dev/null -w '%header{content-encoding}' "$base$asset")" = br ] ||
  fail "$asset is not served brotli-compressed"
pass "brotli $asset"
expect 404 /random
# Content API. The title index builds in the background after startup.
for i in $(seq 1 30); do
  grep -q '"title_index":true' <<<"$(curl -fs "$base/api/v1/collections")" && break
  [ "$i" = 30 ] && fail "title index not built after 30s"
  sleep 1
done
expect 200 /api/v1/collections 'access-control-allow-origin: \*' "\"collection\":\"$zim\""
expect 200 '/api/v1/suggest?q=bowlnie' '' '"title":"Bowline"'
expect 200 "/api/v1/article/$zim/Bowline" 'cache-control: public, max-age=31536000, immutable' '"toc":\['
expect 200 '/api/v1/article/wikipedia_en_knots_maxi/Bowline?format=markdown' 'content-type: text/markdown' '^# Bowline'
expect 404 /api/v1/article/wikipedia_en_knots_maxi/No_such_article
expect 200 /api/v1/random '' '"path":'
expect 200 '/api/v1/search?q=bowline' '' '"total":'
expect 404 /api/v1/nothing
# MCP: stateless JSON-RPC over POST, no session, no foreign origins.
rpc() {
  curl -s -D - -X POST "$base/mcp" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    "${@:2}" --data "$1"
}
init='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"1"}}}'
out=$(rpc "$init")
grep -q '"serverInfo":{"name":"lorehouse"' <<<"$out" || fail "/mcp initialize: $out"
grep -qi '^mcp-session-id' <<<"$out" && fail "/mcp issued a session id"
pass "200 /mcp initialize"
out=$(rpc '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_summary","arguments":{"collection":"wikipedia_en_knots_maxi","path":"Bowline"}}}')
grep -q 'The bowline' <<<"$out" || fail "/mcp get_summary: $out"
pass "200 /mcp get_summary"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$base/mcp" -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -H 'Origin: https://evil.example' --data "$init")
[ "$code" = 403 ] || fail "/mcp answered $code to a foreign Origin"
pass "403 /mcp foreign Origin"
[ "$(curl -s -o /dev/null -w '%{http_code}' "$base/mcp")" = 405 ] || fail "GET /mcp is not 405"
pass "405 GET /mcp"
expect 200 /opensearch.xml 'content-type: application/opensearchdescription\+xml' 'suggest\?format=opensearch'
expect 200 /kiwix/catalog/v2/entries 'sandbox allow-scripts allow-popups' "$zim"
expect 200 /kiwix/content/wikipedia_en_knots_maxi/Bowline 'cache-control: public, max-age=60' 'Bowline'
expect 200 "/kiwix/raw/$zim/content/Bowline" 'cache-control: public, max-age=31536000, immutable'
expect 200 '/kiwix/search?books.name=wikipedia_en_knots_maxi&pattern=bowline&format=xml' '' '<rss'
expect 200 '/kiwix/suggest?content=wikipedia_en_knots_maxi&term=bowl' '' 'Bowline'
expect 302 '/kiwix/random?content=wikipedia_en_knots_maxi'
expect 404 /kiwix/
expect 404 /kiwix/viewer
# Sign-in isn't configured in this run: the public site works, accounts answer 503.
expect 503 /api/me '' 'sign_in_not_configured'
expect 405 /auth/logout
headers=$(curl -s -D - -o /dev/null "$base/kiwix/content/$zim/Bowline")
if grep -qi 'allow-same-origin' <<<"$headers"; then
  fail "proxied content allows same-origin"
fi
pass "no allow-same-origin"

metrics=$(curl -fs "http://127.0.0.1:$metrics_port/metrics") || fail "metrics: no answer"
grep -q '^lorehouse_kiwix_up 1' <<<"$metrics" || fail "metrics: lorehouse_kiwix_up is not 1"
pass "metrics"

for i in $(seq 1 30); do
  health=$(docker inspect -f '{{.State.Health.Status}}' "$name")
  [ "$health" = healthy ] && break
  [ "$i" = 30 ] && fail "container health is $health"
  sleep 1
done
pass "docker health: healthy"

backup=$(docker exec "$name" lorehouse backup) || fail "lorehouse backup failed"
[ -s "$data/${backup#/data/}" ] || fail "backup $backup is missing or empty"
if docker exec "$name" lorehouse backup "$backup" >/dev/null 2>&1; then
  fail "backup overwrote $backup"
fi
pass "online backup: $backup"

notices=$(mktemp -d)
docker cp -q "$name:/licenses" "$notices/licenses"
for f in LICENSE THIRD_PARTY_NOTICES kiwix-tools/COPYING kiwix-tools/SOURCE.md; do
  [ -s "$notices/licenses/$f" ] || fail "/licenses/$f missing or empty"
done
grep -q 'prometheus/client_golang' "$notices/licenses/THIRD_PARTY_NOTICES" || fail "THIRD_PARTY_NOTICES lacks Go modules"
grep -q 'svelte@' "$notices/licenses/THIRD_PARTY_NOTICES" || fail "THIRD_PARTY_NOTICES lacks npm packages"
rm -rf "$notices"
pass "/licenses"

echo "smoke test passed: $image"
