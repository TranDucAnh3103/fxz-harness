#!/usr/bin/env bash
# Biên dịch fork-persional/9router-go tương thích Intel Pentium P6200 (GOAMD64=v1, CGO_ENABLED=0)
set -euo pipefail

ROUTER_REPO="${ROUTER_REPO:-https://github.com/fork-persional/9router-go.git}"
ROUTER_REF="${ROUTER_REF:-main}"
LOCAL_SIBLING_DIR="${LOCAL_SIBLING_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)/9router-go}"
OUT_BIN="${OUT_BIN:-./dist/linux-amd64/9router-go}"

if [ -d "$LOCAL_SIBLING_DIR/.git" ]; then
  BUILD_DIR="$LOCAL_SIBLING_DIR"
else
  BUILD_DIR="/tmp/9router-go-build"
  rm -rf "$BUILD_DIR"
  git clone --depth 1 --branch "$ROUTER_REF" "$ROUTER_REPO" "$BUILD_DIR"
fi

mkdir -p "$(dirname "$OUT_BIN")"
OUT_ABS="$(cd "$(dirname "$OUT_BIN")" && pwd)/$(basename "$OUT_BIN")"

pushd "$BUILD_DIR" >/dev/null
export GOOS=linux
export GOARCH=amd64
export GOAMD64=v1
export CGO_ENABLED=0
./build.sh
cp ./9router-go "$OUT_ABS"
popd >/dev/null

chmod +x "$OUT_ABS"
echo "Built fork-persional/9router-go (GOAMD64=v1 CGO_ENABLED=0) at $OUT_ABS"
