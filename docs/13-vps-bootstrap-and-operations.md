# Hướng dẫn Cài đặt & Vận hành VPS (`homeserver` / Ubuntu Linux)

Tài liệu tham khảo vận hành cho cả người dùng và AI Agent sau khi hoàn tất quy trình cài đặt trong [12-agent-quickstart-and-fork-guide.md](./12-agent-quickstart-and-fork-guide.md).

---

## 1. Yêu cầu Hệ thống & Kiểm tra CPU (`GOAMD64=v1`)

| Thành phần | Tối thiểu | Khuyến nghị |
| :--- | :--- | :--- |
| **Hệ điều hành** | Ubuntu 22.04+ / Debian 12+ | Ubuntu 24.04 LTS |
| **Kiến trúc CPU** | `x86_64` (kể cả CPU cũ không AVX) hoặc `arm64` | 2 vCPU+ |
| **RAM khả dụng cho Harness** | ~180 MiB trống | `>= 512 MiB` trống |
| **Tiện ích trên VPS** | `systemd`, `curl`, `sqlite3`, `gh` CLI | + `tailscale` (cho Link Portal riêng tư) |

Kiểm tra nhanh tập lệnh CPU trên VPS:

```bash
uname -m
grep -m1 "model name" /proc/cpuinfo
grep -o "avx" /proc/cpuinfo | head -n1 || echo "NO-AVX -> bat buoc build voi GOAMD64=v1"
```

* Nếu không có `avx` (Pentium/Celeron/Atom đời cũ): **BẮT BUỘC** biên dịch toàn bộ Go binaries (`fxz-harness`, `picoclaw`, `9router-go`) với `GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0` để tránh lỗi `SIGILL (Illegal instruction)`.

---

## 2. Thứ tự Khởi động `systemd` (Boot-First Priority)

Khi VPS mất điện và bật lại, thứ tự khởi động chuẩn là:

1. `network-online.target` & `tailscaled.service`
2. `9router.service` (LLM API gateway cục bộ tại `127.0.0.1:20128`)
3. `webhook-bridge.service` (Vault, PR Notify Watcher, YouTube/Quota Watcher, BootReporter, Link Portal tại `:8090` & `<TAILSCALE_IP>:8091`)
4. `picoclaw.service` (Discord Gateway Bot + Cron + MCP client)

Tham khảo các file unit trong [deploy/systemd/](../deploy/systemd/):
- `9router.service`
- `webhook-bridge.service`
- `picoclaw.service`

Sau khi đặt vào `/etc/systemd/system/`, kích hoạt đồng bộ:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now 9router webhook-bridge picoclaw
systemctl status 9router webhook-bridge picoclaw --no-pager
```

---

## 3. Phân vùng Mạng & Bảo mật

| Dịch vụ | Bind Address | Ghi chú |
| :--- | :--- | :--- |
| `9router` | `127.0.0.1:20128` | Chỉ nội bộ localhost |
| `webhook-bridge` HTTP + Vault | `127.0.0.1:8090` | Chỉ nội bộ localhost (trừ khi bạn đặt reverse proxy cho GitHub Webhook) |
| **Tailscale Link Portal** | `<TAILSCALE_IP>:8091` | Chỉ truy cập được từ các máy nằm trong mạng Tailscale của bạn |
| `picoclaw` | `127.0.0.1:18790` | Outbound WebSocket tới Discord Gateway (không cần mở port inbound) |

* **Vault mã hóa (`vault.enc`):** Lưu tại `/opt/harness-agent/secrets/vault.enc` (AES-256-GCM). Mã PIN Root 6 số được hash bằng PBKDF2-HMAC-SHA256 (100.000 vòng), phiên mở khóa giữ tối đa 30 ngày trong vault.
* **Quên PIN Root:** Có thể đặt lại bằng `/np-set-pin` kèm `VAULT_RESET_KEY` khai báo trong `/opt/harness-agent/config/harness.env` (không bao giờ chia sẻ key này ra chat).

---

## 4. Sao lưu & Phục hồi Dữ liệu

### 4.1. Lịch Backup Mã hóa Tự động Hằng đêm (`03:00 – 03:30 UTC+7`)

Hệ thống chạy 3 tác vụ cron lệch giờ của user `stephen` (trên VPS theo giờ UTC là `20:00`, `20:15`, `20:30`), nén stream và mã hóa bất đối xứng bằng `age` (VPS **chỉ lưu Public Key** `age1...`, **không lưu Private Key** ra đĩa) rồi đồng bộ GFS lên Google Drive:

| Hệ thống | Lịch chạy (ICT) | Thư mục Google Drive | Script trên VPS |
| :--- | :--- | :--- | :--- |
| **WaveLink MySQL** | `03:00` hằng ngày | `gdrive:WaveLink-Backups/{daily,weekly,monthly}` | `/home/stephen/wavelink-audio-app/deploy/scripts/{backup,restore}-db-gdrive.sh` |
| **MemoStack MongoDB** | `03:15` hằng ngày | `gdrive:MemoStack-Backups/{daily,weekly,monthly}` | `/home/stephen/memostack/deploy/scripts/{backup,restore}-mongo-gdrive.sh` |
| **Homeserver Infra** | `03:30` hằng ngày | `gdrive:Homeserver-Infra-Backups/{daily,weekly,monthly}` | `/opt/harness-agent/scripts/{backup,restore}-infra-gdrive.sh` |

Dữ liệu Homeserver Infra gồm online WAL snapshot của:
1. `/opt/harness-agent/data/webhook-bridge.db` & `/home/stephen/nodepilot/data/hscc.db` (qua Python `sqlite3.backup()`, **không copy file đang mở**).
2. `/opt/harness-agent/secrets/vault.enc` & `/opt/harness-agent/config/{harness.env,picoclaw-config.json,discord-policy.json}`.
3. Cấu hình hệ thống: `/etc/nginx/sites-available/homeserver-proxy.conf`, `/home/stephen/watchtower/docker-compose.yml`, `/etc/cloudflared/homeserver-main.env`.

---

### 4.2. Lệnh Khôi phục Nhanh từ Windows (Không lưu Private Key lên VPS)

Toàn bộ các script `restore-*-gdrive.sh` đều hỗ trợ cờ `--key-stdin`: khóa bí mật `AGE-SECRET-KEY-1...` trên máy Windows được truyền thẳng qua SSH `stdin` vào `/dev/shm` (`chmod 600`) và **tự động hủy (`shred -u`) ngay khi xong**, không bao giờ ghi khóa lên ổ cứng VPS.

```powershell
# 0. Kiểm tra danh sách bản backup trên Google Drive (chỉ đọc, chưa cần Private Key)
ssh homeserver "/opt/harness-agent/scripts/restore-infra-gdrive.sh --list all"
ssh homeserver "/home/stephen/wavelink-audio-app/deploy/scripts/restore-db-gdrive.sh --list daily"
ssh homeserver "/home/stephen/memostack/deploy/scripts/restore-mongo-gdrive.sh --list daily"

# 1. Đặt đường dẫn file Private Key Age trên máy Windows
$KEY = "F:\Build\wavelink-audio-app\.secrets\gdrive-backup\wavelink-backup-age-private.key"

# 2A. Khôi phục WaveLink MySQL từ bản mới nhất trên Drive (tự tạo pre-backup trước khi ghi đè)
Get-Content $KEY -Raw | ssh homeserver "/home/stephen/wavelink-audio-app/deploy/scripts/restore-db-gdrive.sh --from-gdrive latest --tier daily --key-stdin"

# 2B. Khôi phục MemoStack MongoDB từ bản mới nhất trên Drive (--drop để thay thế sạch dữ liệu)
Get-Content $KEY -Raw | ssh homeserver "/home/stephen/memostack/deploy/scripts/restore-mongo-gdrive.sh --from-gdrive latest --tier daily --key-stdin --drop"

# 2C. Giải nén & kiểm tra toàn vẹn Homeserver Infra vào thư mục staging an toàn (/var/backups/homeserver-infra/restored_*)
Get-Content $KEY -Raw | ssh homeserver "/opt/harness-agent/scripts/restore-infra-gdrive.sh --from-gdrive latest --tier daily --key-stdin"

# Kiểm thử giải mã an toàn (0 thay đổi DB thực tế): thêm cờ --verify-only
Get-Content $KEY -Raw | ssh homeserver "/home/stephen/wavelink-audio-app/deploy/scripts/restore-db-gdrive.sh --from-gdrive latest --key-stdin --verify-only"
```

---

### 4.3. Khôi phục Không cần gõ Lệnh từ Discord (Bắt buộc OTP Gmail, 0 LLM Token)

Mọi lệnh bên dưới đi thẳng qua `picoclaw` → kênh IPC mã hóa AES-256-GCM → `webhook-bridge` (tốn `0` token AI và chỉ trả lời ở chế độ Ephemeral chỉ mình bạn thấy):

1. `/backup-list [target] [tier]`: Xem nhanh các bản backup hiện có trên Google Drive (`wavelink`, `memostack`, `infra`, `all`) và trạng thái khóa giải mã.
2. `/backup-set-key` *(tùy chọn, hoặc nạp sẵn 1 lần qua CLI)*: Mở popup ẩn nhập **Mã PIN Root 6 số** + **Private Key Age** để lưu mã hóa AES-256-GCM vào `/opt/harness-agent/secrets/vault.enc` (hoặc nạp 1 lần từ Windows: `Get-Content $KEY -Raw | ssh homeserver "sudo -u harness /opt/harness-agent/current/bin/webhook-bridge --vault-dir /opt/harness-agent/secrets --import-backup-key-stdin"`). Sau khi nạp, trên giao diện Discord **không cần dán lại khóa nữa**.
3. **Bước 1 — Xin mã OTP Gmail**: Chạy `/backup-restore target:<wavelink|memostack|infra> send_otp:true` (hoặc `/sec-otp-request purpose:restore_backup`). Hệ thống gửi mã OTP 6 số (hiệu lực **5 phút**, nhập sai quá 3 lần khóa 15 phút) qua OxMail về Gmail cá nhân.
4. **Bước 2 — Xác nhận trên Popup ẩn**: Chạy `/backup-restore target:<...> mode:<restore|verify_only>`:
   - Nhập **Mã OTP 6 số** từ Gmail.
   - Gõ xác nhận `RESTORE` (hoặc `VERIFY` nếu chạy `verify_only`).
   - Dán khóa `AGE-SECRET-KEY-1...` *(bỏ trống nếu đã lưu ở Bước `/backup-set-key`)*.

> **Phân quyền `sudoers` bắt buộc trên VPS:** User `harness` chỉ được `NOPASSWD` chạy đúng 3 script `restore-*-gdrive.sh` dưới quyền user `stephen` qua `HARNESS_BACKUP_CTL` trong `/etc/sudoers.d/harness` (và unit `webhook-bridge.service` không bật `NoNewPrivileges=true`).

---

## 5. Nâng cấp Phiên bản (Atomic Symlink) & Rollback

```bash
NEW_VER="v0.4.2"
OLD_VER="$(cat /opt/harness-agent/VERSION)"

# 1. Tạo thư mục release mới & copy các binary giữ nguyên từ bản cũ
sudo mkdir -p /opt/harness-agent/releases/${NEW_VER}/bin
sudo cp -a /opt/harness-agent/current/bin/* /opt/harness-agent/releases/${NEW_VER}/bin/

# 2. Ghi đè binary mới vừa build & phân quyền chạy
# (scp dist/linux-amd64/{webhook-bridge,picoclaw,...} vào /opt/harness-agent/releases/${NEW_VER}/bin/)
chmod +x /opt/harness-agent/releases/${NEW_VER}/bin/*

# 3. Đồng bộ workspace rules (TUYỆT ĐỐI KHÔNG ghi đè memory/MEMORY.md!)
# scp picoclaw-workspace/{IDENTITY.md,SOUL.md,AGENTS.md} -> /opt/harness-agent/data/picoclaw-workspace/

# 4. Chuyển symlink atomic & restart services
echo "${NEW_VER}" > /opt/harness-agent/VERSION
ln -sfn /opt/harness-agent/releases/${NEW_VER} /opt/harness-agent/current
sudo systemctl restart webhook-bridge picoclaw

# 5. Thông báo bản mới lên kênh #thong-bao
set -a; source /opt/harness-agent/config/harness.env; set +a
/opt/harness-agent/current/bin/webhook-bridge --announce-release "${NEW_VER}" --notes-file /tmp/release-notes.md
```

**Rollback nhanh (< 5 giây) nếu bản mới gặp sự cố:**

```bash
echo "${OLD_VER}" > /opt/harness-agent/VERSION
ln -sfn /opt/harness-agent/releases/${OLD_VER} /opt/harness-agent/current
sudo systemctl restart webhook-bridge picoclaw
```

---

## 6. Xử lý Sự cố Thường gặp

| Hiện tượng | Nguyên nhân phổ biến | Cách khắc phục |
| :--- | :--- | :--- |
| Service crash ngay với `SIGILL` | Binary được build mặc định có AVX trên CPU cũ không AVX | Build lại với `GOAMD64=v1 CGO_ENABLED=0` |
| PR Watcher không thấy PR ở repo private | `gh auth status` trên VPS hết hạn hoặc chưa login | Chạy `gh auth login` bằng user chạy service (`stephen` / user VPS) |
| Slash command Discord không hiện / báo lỗi kênh | Chưa bật `MESSAGE CONTENT INTENT` hoặc bot thiếu `Manage Channels` / `discord-policy.json` sai ID | Chạy lại `scripts/setup-discord-channels.py`, cập nhật `discord-policy.json` và `systemctl restart picoclaw` |
| `/yt-connect` báo "Ứng dụng không phản hồi" | Nhãn TextInput trong Discord Modal vượt quá 45 ký tự | Đảm bảo dùng bản `picoclaw` có `fxzModalSpec` (từ FXZ `v0.4.1+`) |
| Link Portal `:8091` không truy cập được | Tailscale chưa bật hoặc firewall chặn cổng `8091` trên interface `tailscale0` | Kiểm tra `tailscale status` và cho phép `sudo ufw allow in on tailscale0 to any port 8091` |
