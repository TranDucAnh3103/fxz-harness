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

Các tệp trạng thái quan trọng cần backup định kỳ:

1. `/opt/harness-agent/data/harness.db` (SQLite: ghi chú, trí nhớ dài hạn, watched PRs/playlists)
2. `/opt/harness-agent/data/webhook-bridge.db` (SQLite: dedup webhook, outbox)
3. `/opt/harness-agent/data/picoclaw-workspace/memory/MEMORY.md` (trí nhớ tự học đồng bộ dạng Markdown)
4. `/opt/harness-agent/secrets/vault.enc` & `/opt/harness-agent/config/{harness.env,picoclaw-config.json,discord-policy.json}`

> **[CẢNH BÁO]** Khi chạy backup SQLite đang hoạt động ở chế độ `WAL`, luôn dùng `sqlite3 <db> ".backup '<dest>'"` thay vì copy thô file `.db` đang mở.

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
