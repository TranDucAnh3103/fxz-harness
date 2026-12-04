#!/usr/bin/env bash
# Biên dịch fork-persional/picoclaw tương thích Intel Pentium P6200 (GOAMD64=v1, CGO_ENABLED=0)
set -euo pipefail

PICOCLAW_REPO="${PICOCLAW_REPO:-https://github.com/fork-persional/picoclaw.git}"
PICOCLAW_REF="${PICOCLAW_REF:-main}"
LOCAL_SIBLING_DIR="${LOCAL_SIBLING_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)/picoclaw}"
OUT_BIN="${OUT_BIN:-./dist/linux-amd64/picoclaw}"

if [ -d "$LOCAL_SIBLING_DIR/.git" ]; then
  BUILD_DIR="$LOCAL_SIBLING_DIR"
else
  BUILD_DIR="/tmp/picoclaw-build"
  rm -rf "$BUILD_DIR"
  git clone --depth 1 --branch "$PICOCLAW_REF" "$PICOCLAW_REPO" "$BUILD_DIR"
fi

mkdir -p "$(dirname "$OUT_BIN")"
OUT_ABS="$(cd "$(dirname "$OUT_BIN")" && pwd)/$(basename "$OUT_BIN")"

pushd "$BUILD_DIR" >/dev/null
GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 \
  go build -trimpath -tags "goolm,stdjson" -ldflags="-s -w" -o "$OUT_ABS" ./cmd/picoclaw
popd >/dev/null

chmod +x "$OUT_ABS"
echo "Built fork-persional/picoclaw for Pentium P6200 at $OUT_ABS"
