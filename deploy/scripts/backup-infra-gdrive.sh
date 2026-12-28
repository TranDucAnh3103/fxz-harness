#!/usr/bin/env bash
set -euo pipefail

# Homeserver Infrastructure Encrypted Backup (FXZ Harness + NodePilot SQLite/Config + Nginx/Watchtower)
# - Uses Python sqlite3.backup() for consistent online WAL-safe DB snapshots
# - Streams tar.gz -> age encryption -> rclone Google Drive (0 unencrypted archive on disk)

ENV_BACKUP_FALLBACK="/home/stephen/wavelink-audio-app/env.backup"
if [[ -z "${AGE_PUBLIC_KEY:-}" && -f "${ENV_BACKUP_FALLBACK}" ]]; then
  AGE_PUBLIC_KEY="$(grep -E '^AGE_PUBLIC_KEY=' "${ENV_BACKUP_FALLBACK}" | head -n1 | cut -d= -f2- | tr -d '\r')"
fi

if [[ -z "${AGE_PUBLIC_KEY:-}" ]]; then
  echo "ERROR: Thiếu AGE_PUBLIC_KEY (không tìm thấy trong env hoặc ${ENV_BACKUP_FALLBACK})." >&2
  exit 1
fi

BACKUP_DIR="${INFRA_BACKUP_DIR:-/var/backups/homeserver-infra}"
RCLONE_REMOTE="${RCLONE_REMOTE:-gdrive}"
GDRIVE_FOLDER="${INFRA_GDRIVE_FOLDER:-Homeserver-Infra-Backups}"

for bin in python3 tar gzip age sha256sum rclone; do
  command -v "$bin" >/dev/null 2>&1 || { echo "ERROR: Thiếu công cụ '$bin'." >&2; exit 1; }
done

sudo mkdir -p "${BACKUP_DIR}"
sudo chown stephen:stephen "${BACKUP_DIR}"
chmod 700 "${BACKUP_DIR}"

STAGE_DIR="$(mktemp -d)"
chmod 700 "${STAGE_DIR}"
TIMESTAMP="$(date +%Y-%m-%d_%H%M%S)"
OUT_FILE="${BACKUP_DIR}/homeserver_infra_${TIMESTAMP}.tar.gz.age"
TMP_FILE="${OUT_FILE}.tmp"

cleanup() {
  sudo rm -rf "${STAGE_DIR}" 2>/dev/null || rm -rf "${STAGE_DIR}" 2>/dev/null || true
  rm -f "${TMP_FILE}" 2>/dev/null || true
}
trap cleanup EXIT

# 1. Online consistent SQLite snapshots (requires sudo to read harness-owned DB)
sudo python3 - "${STAGE_DIR}" <<'PY'
import os, sqlite3, sys

stage = sys.argv[1]
dbs = [
    ("/opt/harness-agent/data/webhook-bridge.db", os.path.join(stage, "webhook-bridge.db")),
    ("/home/stephen/nodepilot/data/hscc.db", os.path.join(stage, "hscc.db")),
    ("/srv/cloudreve/data/cloudreve.db", os.path.join(stage, "cloudreve.db")),
]
for src, dst in dbs:
    if os.path.exists(src):
        s_conn = sqlite3.connect(f"file:{src}?mode=ro", uri=True, timeout=10.0)
        d_conn = sqlite3.connect(dst)
        with d_conn:
            s_conn.backup(d_conn)
        d_conn.close()
        s_conn.close()
PY

# 2. Copy critical configs & encrypted vault secrets into staging
sudo mkdir -p "${STAGE_DIR}/harness-config" "${STAGE_DIR}/harness-secrets" "${STAGE_DIR}/system"
sudo cp -a /opt/harness-agent/config/. "${STAGE_DIR}/harness-config/" 2>/dev/null || true
sudo cp -a /opt/harness-agent/secrets/. "${STAGE_DIR}/harness-secrets/" 2>/dev/null || true
sudo cp -a /etc/nginx/sites-available/homeserver-proxy.conf "${STAGE_DIR}/system/" 2>/dev/null || true
sudo cp -a /home/stephen/watchtower/docker-compose.yml "${STAGE_DIR}/system/watchtower-docker-compose.yml" 2>/dev/null || true
sudo cp -a /etc/cloudflared/homeserver-main.env "${STAGE_DIR}/system/" 2>/dev/null || true
sudo cp -a /srv/cloudreve/data/storage_pools.json "${STAGE_DIR}/system/cloudreve-storage_pools.json" 2>/dev/null || true
sudo cp -a /home/stephen/cloudreve/docker-compose.yml "${STAGE_DIR}/system/cloudreve-docker-compose.yml" 2>/dev/null || true

# 3. Stream tar.gz -> age encrypted output
sudo tar -C "${STAGE_DIR}" -czf - . | age -r "${AGE_PUBLIC_KEY}" -o "${TMP_FILE}"
mv "${TMP_FILE}" "${OUT_FILE}"
chmod 600 "${OUT_FILE}"

FILE_BYTES="$(wc -c < "${OUT_FILE}")"
if [[ "${FILE_BYTES}" -lt 256 ]]; then
  echo "ERROR: Archive quá nhỏ (${FILE_BYTES} bytes)." >&2
  rm -f "${OUT_FILE}"
  exit 1
fi

(cd "${BACKUP_DIR}" && sha256sum "$(basename "${OUT_FILE}")" > "$(basename "${OUT_FILE}").sha256")
chmod 600 "${OUT_FILE}.sha256"
echo "Encrypted Infra backup created: ${OUT_FILE} (${FILE_BYTES} bytes)"

# 4. Upload to Google Drive (GFS: daily / weekly / monthly)
rclone mkdir "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/daily"
rclone mkdir "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/weekly"
rclone mkdir "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/monthly"

rclone copy "${OUT_FILE}" "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/daily/" --retries 3 --low-level-retries 5
rclone copy "${OUT_FILE}.sha256" "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/daily/" --retries 3

if [[ "$(date +%u)" -eq 7 ]]; then
  rclone copy "${OUT_FILE}" "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/weekly/" --retries 3
fi
if [[ "$(date +%d)" == "01" ]]; then
  rclone copy "${OUT_FILE}" "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/monthly/" --retries 3
fi

rclone delete "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/daily/" --min-age 7d || true
rclone delete "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/weekly/" --min-age 28d || true
rclone delete "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/monthly/" --min-age 180d || true

ls -1t "${BACKUP_DIR}"/*.tar.gz.age 2>/dev/null | tail -n +3 | while IFS= read -r old; do
  rm -f "${old}" "${old}.sha256"
done

echo "Homeserver Infra backup & Google Drive sync completed successfully."
