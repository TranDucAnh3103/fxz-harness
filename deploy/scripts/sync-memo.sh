#!/bin/bash
# Run as root on the MemoStack host. Keep unrelated dotenv entries private.
set -euo pipefail
source_file=/home/stephen/memostack/.env
target=/run/harness-memo
install -d -o root -g harness -m 0750 "$target"
tmp=$(mktemp "$target/.env.XXXXXX")
trap 'rm -f "$tmp"' EXIT
awk '/^JWT_SECRET=/ {print; n++; if (length($0)<=11) exit 1} END {if(n!=1) exit 1}' "$source_file" > "$tmp"
chgrp harness "$tmp"
chmod 0640 "$tmp"
mv -f "$tmp" "$target/jwt.env"
