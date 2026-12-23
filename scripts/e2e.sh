#!/usr/bin/env bash
# Browser smoke tests (web/e2e) against a built Lorehouse image, with the
# knots ZIM and the fake OIDC provider (internal/auth/authtest/fakeoidc).
#
# The provider runs in the Lorehouse container's network namespace, so the
# same issuer URL, http://127.0.0.1:18081, works for the server (loopback
# inside the container) and for the browser (the published port).
# Every request reaches Lorehouse from Docker's gateway address, so the
# per-IP limits are raised for the run.
set -euo pipefail

image=${1:?usage: scripts/e2e.sh IMAGE}
zim=wikipedia_en_knots_maxi_2026-10
zim_dir=${ZIM_DIR:-$PWD/.cache/zim}
port=${E2E_PORT:-18080}
idp_port=${E2E_IDP_PORT:-18081}
name=lorehouse-e2e-$$

mkdir -p "$zim_dir"
if [ ! -f "$zim_dir/$zim.zim" ]; then
  curl -fsSL --retry 3 -o "$zim_dir/$zim.zim.part" "https://download.kiwix.org/zim/wikipedia/$zim.zim"
  mv "$zim_dir/$zim.zim.part" "$zim_dir/$zim.zim"
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/lorehouse-e2e.XXXXXX")
mkdir -p "$work/data/zim" "$work/bin"
cp "$zim_dir/$zim.zim" "$work/data/zim/"

# A static fake provider for the image's architecture; the image has no shell.
arch=$(docker image inspect -f '{{.Architecture}}' "$image")
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$work/bin/fakeoidc" ./internal/auth/authtest/fakeoidc
chmod 755 "$work/bin/fakeoidc"

cleanup() {
  status=$?
  if [ $status -ne 0 ]; then
    echo "--- lorehouse logs"
    docker logs "$name" 2>&1 | tail -40 || true
    echo "--- fake provider logs"
    docker logs "$name-idp" 2>&1 | tail -20 || true
  fi
  docker rm -f "$name-idp" "$name" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit $status
}
trap cleanup EXIT

# As the owner of the data directory, as compose.yaml documents for bind
# mounts, so cleanup can remove what Lorehouse wrote there.
docker run -d --name "$name" --user "$(id -u):$(id -g)" \
  --read-only --tmpfs /tmp:size=64m --cap-drop ALL --security-opt no-new-privileges \
  -p "127.0.0.1:$port:8080" -p "127.0.0.1:$idp_port:$idp_port" \
  -e PUBLIC_URL="http://localhost:$port" -e TRUSTED_PROXIES=127.0.0.1/32 \
  -e OIDC_ISSUER_URL="http://127.0.0.1:$idp_port" -e OIDC_CLIENT_ID=lorehouse -e OIDC_CLIENT_SECRET=test-secret \
  -e AUTH_RATE=10000 -e SEARCH_RATE=10000 -e ARTICLE_RATE=10000 -e REQUEST_RATE=100000 \
  -v "$work/data:/data" \
  "$image" >/dev/null
docker run -d --name "$name-idp" --network "container:$name" \
  -v "$work/bin/fakeoidc:/fakeoidc:ro" --entrypoint /fakeoidc \
  "$image" -addr ":$idp_port" -issuer "http://127.0.0.1:$idp_port" >/dev/null

base=http://localhost:$port
for i in $(seq 1 60); do
  # Ready: kiwix-serve up, sign-in discovered (401, not 503), title index built.
  if curl -fs "$base/readyz" >/dev/null 2>&1 &&
    [ "$(curl -s -o /dev/null -w '%{http_code}' "$base/api/me")" = 401 ] &&
    grep -q '"title_index":true' <<<"$(curl -fs "$base/api/v1/collections")"; then
    break
  fi
  [ "$i" = 60 ] && { echo "Lorehouse not ready after 60s" >&2; exit 1; }
  sleep 1
done

cd web
BASE_URL=$base npx playwright test
