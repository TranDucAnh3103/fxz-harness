#!/usr/bin/env bash
# Chuẩn bị bản build cho fork-persional/9router (Node.js standalone server trên cổng 20128)
set -euo pipefail

ROUTER_REPO="${ROUTER_REPO:-https://github.com/fork-persional/9router.git}"
ROUTER_REF="${ROUTER_REF:-master}"
LOCAL_SIBLING_DIR="${LOCAL_SIBLING_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)/9router}"
OUT_DIR="${OUT_DIR:-/opt/9router}"

if [ -d "$LOCAL_SIBLING_DIR/.git" ]; then
  SRC_DIR="$LOCAL_SIBLING_DIR"
else
  SRC_DIR="/tmp/9router-build"
  rm -rf "$SRC_DIR"
  git clone --depth 1 --branch "$ROUTER_REF" "$ROUTER_REPO" "$SRC_DIR"
fi

pushd "$SRC_DIR" >/dev/null
npm ci
npm run build
popd >/dev/null

echo "Built fork-persional/9router in $SRC_DIR (standalone bundle: $SRC_DIR/.next/standalone)"
echo "Deploy to $OUT_DIR and run via deploy/systemd/9router.service"
