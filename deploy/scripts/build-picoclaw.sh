#!/usr/bin/env bash
# Clone và biên dịch Sipeed PicoClaw tương thích Intel Pentium P6200 (GOAMD64=v1, CGO_ENABLED=0)
set -euo pipefail

PICOCLAW_REPO="${PICOCLAW_REPO:-https://github.com/sipeed/picoclaw.git}"
PICOCLAW_REF="${PICOCLAW_REF:-main}"
WORK_DIR="${WORK_DIR:-/tmp/picoclaw-build}"
OUT_BIN="${OUT_BIN:-./dist/linux-amd64/picoclaw}"

rm -rf "$WORK_DIR"
git clone --depth 1 --branch "$PICOCLAW_REF" "$PICOCLAW_REPO" "$WORK_DIR"

pushd "$WORK_DIR" >/dev/null
GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0 \
  go build -trimpath -ldflags="-s -w" -o picoclaw ./cmd/picoclaw
popd >/dev/null

mkdir -p "$(dirname "$OUT_BIN")"
cp "$WORK_DIR/picoclaw" "$OUT_BIN"
chmod +x "$OUT_BIN"
echo "Built PicoClaw for Pentium P6200 at $OUT_BIN"
