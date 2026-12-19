#!/usr/bin/env bash
# Keeps toolchain versions in sync with their single sources of truth:
# - the Dockerfile golang image must be >= the go.mod `go` directive (and toolchain, if set);
# - the Dockerfile node image must match web/package.json engines.node.
set -euo pipefail
cd "$(dirname "$0")/.."

fail=0
majmin() { awk -F. '{ printf "%d %d\n", $1, $2 }' <<<"$1"; }
ge() { # ge A B: version A >= B by major.minor
  read -r a1 a2 < <(majmin "$1")
  read -r b1 b2 < <(majmin "$2")
  ((a1 > b1 || (a1 == b1 && a2 >= b2)))
}

docker_go=$(sed -nE 's/^FROM .*golang:([0-9]+\.[0-9]+)[^ ]* .*/\1/p' Dockerfile | head -1)
mod_go=$(awk '$1 == "go" { print $2 }' go.mod)
mod_toolchain=$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2 }' go.mod)
[ -n "$docker_go" ] || { echo "Dockerfile: no golang image found"; exit 1; }
for want in "$mod_go" $mod_toolchain; do
  if ge "$docker_go" "$want"; then
    echo "ok: Dockerfile golang $docker_go >= go.mod $want"
  else
    echo "FAIL: Dockerfile golang $docker_go is older than go.mod $want"
    fail=1
  fi
done

docker_node=$(sed -nE 's/^FROM .*node:([0-9]+)[^ ]* .*/\1/p' Dockerfile | head -1)
engines_node=$(node -p 'require("./web/package.json").engines.node')
if [ "$docker_node" = "$engines_node" ]; then
  echo "ok: Dockerfile node $docker_node = web/package.json engines.node $engines_node"
else
  echo "FAIL: Dockerfile node $docker_node != web/package.json engines.node $engines_node"
  fail=1
fi
exit $fail
