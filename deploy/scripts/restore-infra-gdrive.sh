#!/usr/bin/env bash
set -euo pipefail

# Homeserver Infrastructure Encrypted Restore & Verification Script
# Safe by design: extracts decrypted files into a staging directory and verifies
# SQLite WAL backups via PRAGMA integrity_check instead of overwriting live running DBs.
#
# Usage:
#   ./restore-infra-gdrive.sh --list [daily|weekly|monthly|all]
#   ./restore-infra-gdrive.sh --from-gdrive <latest|tier/file|file> [--tier daily|weekly|monthly] --verify-checksum
#   ./restore-infra-gdrive.sh --from-gdrive <latest|tier/file|file> [--tier daily|weekly|monthly] (--key-file <path> | --key-stdin) [--verify-only] [--extract-to <dir>]
#   ./restore-infra-gdrive.sh <backup.tar.gz.age> <private-key-file> [--verify-only] [--extract-to <dir>]

RCLONE_REMOTE="${RCLONE_REMOTE:-gdrive}"
GDRIVE_FOLDER="${INFRA_GDRIVE_FOLDER:-Homeserver-Infra-Backups}"
BACKUP_DIR="${INFRA_BACKUP_DIR:-/var/backups/homeserver-infra}"

LIST_TIER=""
FROM_GDRIVE=""
TIER="daily"
BACKUP_FILE=""
KEY_FILE=""
KEY_STDIN=false
VERIFY_CHECKSUM=false
VERIFY_ONLY=false
EXTRACT_TO=""

usage() {
  cat >&2 <<'EOF'
Usage:
  restore-infra-gdrive.sh <backup.tar.gz.age> <private-key-file> [--verify-only] [--extract-to <dir>]
  restore-infra-gdrive.sh --list [daily|weekly|monthly|all]
  restore-infra-gdrive.sh --from-gdrive <latest|tier/file|file> [--tier daily|weekly|monthly] (--verify-checksum | --key-file <path> | --key-stdin) [--verify-only] [--extract-to <dir>]
EOF
}

POSITIONAL=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --list)
      if [[ $# -ge 2 && "${2:-}" != --* ]]; then
        LIST_TIER="$2"
        shift 2
      else
        LIST_TIER="daily"
        shift
      fi
      ;;
    --from-gdrive)
      FROM_GDRIVE="${2:?Thiếu tham số cho --from-gdrive}"
      shift 2
      ;;
    --tier)
      TIER="${2:?Thiếu tham số cho --tier (daily|weekly|monthly)}"
      shift 2
      ;;
    --key-file)
      KEY_FILE="${2:?Thiếu đường dẫn key cho --key-file}"
      shift 2
      ;;
    --key-stdin)
      KEY_STDIN=true
      shift
      ;;
    --verify-checksum)
      VERIFY_CHECKSUM=true
      shift
      ;;
    --verify-only)
      VERIFY_ONLY=true
      shift
      ;;
    --extract-to)
      EXTRACT_TO="${2:?Thiếu đường dẫn cho --extract-to}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      while [[ $# -gt 0 ]]; do
        POSITIONAL+=("$1")
        shift
      done
      ;;
    -*)
      echo "ERROR: Cờ không hợp lệ: $1" >&2
      usage
      exit 1
      ;;
    *)
      POSITIONAL+=("$1")
      shift
      ;;
  esac
done

if [[ -n "${LIST_TIER}" ]]; then
  command -v rclone >/dev/null 2>&1 || { echo "ERROR: Thiếu rclone." >&2; exit 1; }
  list_one_tier() {
    local t="$1"
    echo "=== ${RCLONE_REMOTE}:${GDRIVE_FOLDER}/${t} ==="
    rclone lsf "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/${t}" --format "tsp" 2>/dev/null \
      | grep '\.tar\.gz\.age$' | sort -r || echo "(trống)"
  }
  case "${LIST_TIER}" in
    daily|weekly|monthly) list_one_tier "${LIST_TIER}" ;;
    all)
      list_one_tier daily
      list_one_tier weekly
      list_one_tier monthly
      ;;
    *)
      echo "ERROR: --list chỉ hỗ trợ daily | weekly | monthly | all" >&2
      exit 1
      ;;
  esac
  exit 0
fi

TEMP_DIR=""
TEMP_KEY_FILE=""
cleanup() {
  if [[ -n "${TEMP_KEY_FILE}" && -f "${TEMP_KEY_FILE}" ]]; then
    shred -u "${TEMP_KEY_FILE}" 2>/dev/null || rm -f "${TEMP_KEY_FILE}"
  fi
  if [[ -n "${TEMP_DIR}" && -d "${TEMP_DIR}" ]]; then
    rm -rf "${TEMP_DIR}"
  fi
}
trap cleanup EXIT

if [[ -n "${FROM_GDRIVE}" ]]; then
  for bin in rclone sha256sum; do
    command -v "$bin" >/dev/null 2>&1 || { echo "ERROR: Thiếu công cụ '$bin'." >&2; exit 1; }
  done
  case "${TIER}" in
    daily|weekly|monthly) ;;
    *) echo "ERROR: --tier phải là daily | weekly | monthly" >&2; exit 1 ;;
  esac

  TARGET_SPEC="${FROM_GDRIVE}"
  TARGET_TIER="${TIER}"
  TARGET_FILE="${TARGET_SPEC}"
  if [[ "${TARGET_SPEC}" == *"/"* ]]; then
    TARGET_TIER="${TARGET_SPEC%%/*}"
    TARGET_FILE="${TARGET_SPEC#*/}"
  fi

  if [[ "${TARGET_FILE}" == "latest" ]]; then
    TARGET_FILE="$(rclone lsf "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/${TARGET_TIER}" --files-only 2>/dev/null \
      | grep '\.tar\.gz\.age$' | sort -r | head -n1 || true)"
    if [[ -z "${TARGET_FILE}" ]]; then
      echo "ERROR: Không tìm thấy bản backup .tar.gz.age nào trong ${RCLONE_REMOTE}:${GDRIVE_FOLDER}/${TARGET_TIER}/" >&2
      exit 1
    fi
  fi

  TEMP_DIR="$(mktemp -d)"
  chmod 700 "${TEMP_DIR}"
  LOCAL_DOWNLOAD="${TEMP_DIR}/${TARGET_FILE}"

  echo "[1/3] Đang tải từ Google Drive: ${GDRIVE_FOLDER}/${TARGET_TIER}/${TARGET_FILE}..."
  rclone copyto "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/${TARGET_TIER}/${TARGET_FILE}" "${LOCAL_DOWNLOAD}" --retries 3
  chmod 600 "${LOCAL_DOWNLOAD}"

  if rclone copyto "${RCLONE_REMOTE}:${GDRIVE_FOLDER}/${TARGET_TIER}/${TARGET_FILE}.sha256" "${LOCAL_DOWNLOAD}.sha256" --retries 2 2>/dev/null; then
    echo "[2/3] Đang kiểm tra SHA256 checksum..."
    (cd "${TEMP_DIR}" && sha256sum -c "$(basename "${LOCAL_DOWNLOAD}.sha256")")
  else
    echo "[2/3] Không tìm thấy file .sha256 đi kèm trên Google Drive (bỏ qua bước checksum)." >&2
  fi

  if [[ "${VERIFY_CHECKSUM}" == "true" ]]; then
    echo "CHECKSUM OK: ${TARGET_FILE} ($(du -h "${LOCAL_DOWNLOAD}" | cut -f1))"
    exit 0
  fi

  BACKUP_FILE="${LOCAL_DOWNLOAD}"
else
  if [[ ${#POSITIONAL[@]} -ge 1 ]]; then
    BACKUP_FILE="${POSITIONAL[0]}"
  fi
  if [[ ${#POSITIONAL[@]} -ge 2 && -z "${KEY_FILE}" ]]; then
    KEY_FILE="${POSITIONAL[1]}"
  fi
fi

if [[ "${KEY_STDIN}" == "true" ]]; then
  SHM_BASE="/dev/shm"
  [[ -d "${SHM_BASE}" && -w "${SHM_BASE}" ]] || SHM_BASE="/tmp"
  TEMP_KEY_FILE="$(mktemp "${SHM_BASE}/.infra-age-key.XXXXXX")"
  chmod 600 "${TEMP_KEY_FILE}"
  sed '1s/^\xef\xbb\xbf//' | tr -d '\r' | grep -oE 'AGE-SECRET-KEY-1[A-Za-z0-9]+' | head -n1 > "${TEMP_KEY_FILE}" || true
  if [[ ! -s "${TEMP_KEY_FILE}" ]]; then
    echo "ERROR: Không đọc được khóa AGE-SECRET-KEY-1... hợp lệ từ stdin." >&2
    exit 1
  fi
  KEY_FILE="${TEMP_KEY_FILE}"
fi

if [[ -z "${BACKUP_FILE}" || ! -f "${BACKUP_FILE}" ]]; then
  echo "ERROR: Không tìm thấy file backup '${BACKUP_FILE}'." >&2
  usage
  exit 1
fi
if [[ -z "${KEY_FILE}" || ! -f "${KEY_FILE}" ]]; then
  echo "ERROR: Thiếu file khóa bí mật Age (--key-file hoặc --key-stdin)." >&2
  usage
  exit 1
fi

for bin in age tar python3; do
  command -v "$bin" >/dev/null 2>&1 || { echo "ERROR: Thiếu công cụ '$bin'." >&2; exit 1; }
done

if [[ -f "${BACKUP_FILE}.sha256" ]]; then
  echo "Kiểm tra SHA256 cục bộ..."
  (cd "$(dirname "${BACKUP_FILE}")" && sha256sum -c "$(basename "${BACKUP_FILE}.sha256")")
fi

if [[ "${VERIFY_ONLY}" == "true" ]]; then
  echo "[3/3] VERIFY ONLY — Đang giải mã và liệt kê nội dung archive (không giải nén ra đĩa)..."
  COUNT="$(age -d -i "${KEY_FILE}" "${BACKUP_FILE}" | tar -tzf - | wc -l)"
  echo "VERIFY OK: Giải mã thành công '${BACKUP_FILE}' (${COUNT} tệp/thư mục hợp lệ trong archive)."
  exit 0
fi

TIMESTAMP="$(date +%Y-%m-%d_%H%M%S)"
if [[ -z "${EXTRACT_TO}" ]]; then
  mkdir -p "${BACKUP_DIR}"
  chmod 700 "${BACKUP_DIR}"
  EXTRACT_TO="${BACKUP_DIR}/restored_${TIMESTAMP}"
fi
mkdir -p "${EXTRACT_TO}"
chmod 700 "${EXTRACT_TO}"

echo "[3/3] Đang giải mã và giải nén bản sao lưu hạ tầng vào '${EXTRACT_TO}'..."
age -d -i "${KEY_FILE}" "${BACKUP_FILE}" | tar -xzf - -C "${EXTRACT_TO}"

echo "Kiểm tra toàn vẹn các database SQLite đã giải nén..."
python3 - "${EXTRACT_TO}" <<'PY'
import os, sqlite3, sys
root = sys.argv[1]
for name in ("webhook-bridge.db", "hscc.db"):
    p = os.path.join(root, name)
    if os.path.exists(p):
        conn = sqlite3.connect(p)
        res = conn.execute("PRAGMA integrity_check;").fetchone()
        conn.close()
        status = res[0] if res else "unknown"
        print(f"SQLite {name}: integrity_check={status}")
        if status != "ok":
            sys.exit(1)
PY

echo "RESTORE STAGED OK: Đã giải nén & kiểm tra toàn vẹn hạ tầng tại '${EXTRACT_TO}'."
echo "Lưu ý an toàn: Các dịch vụ đang chạy không bị ghi đè nóng; hãy dừng service tương ứng trước khi copy file từ '${EXTRACT_TO}'."
