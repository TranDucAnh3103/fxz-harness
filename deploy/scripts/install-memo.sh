#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
install -m 0755 sync-memo.sh /usr/local/sbin/harness-sync-memo
cat >/etc/systemd/system/harness-memo.service <<'UNIT'
[Unit]
Description=Stage MemoStack JWT for Chronos
Before=picoclaw.service webhook-bridge.service
RequiresMountsFor=/home/stephen/memostack

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/harness-sync-memo

[Install]
WantedBy=multi-user.target
UNIT
cat >/etc/systemd/system/harness-memo.path <<'UNIT'
[Path]
PathChanged=/home/stephen/memostack/.env
Unit=harness-memo.service

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now harness-memo.path harness-memo.service
cd /opt/harness-agent/config
for config in harness.env picoclaw-config.json; do
  sed -i '/MEMOSTACK_ENV_FILE/s|/home/stephen/memostack/.env|/run/harness-memo/jwt.env|g' "$config"
  grep -q 'MEMOSTACK_ENV_FILE.*/run/harness-memo/jwt.env' "$config"
done
systemctl try-restart webhook-bridge.service picoclaw.service
