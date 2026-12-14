# Release Notes — FXZ harness (`homeserver310306`)

Phiên bản hiện tại: **`v1.7.4`** (`2026-12-14`)
Host: `homeserver310306` (`NO AVX`, `GOAMD64=v1 CGO_ENABLED=0`) · Đồng bộ kênh: Discord (`Chronos` & `webhook-bridge`)

---

## Bản phát hành mới nhất: `v1.7.4`

### 1. Hợp nhất `/google-connect` (thêm `youtube.readonly`) & Xóa `/yt-connect`
- Gộp scope `https://www.googleapis.com/auth/youtube.readonly` vào `/google-connect`, dùng chung 1 token cho Gmail, Google Calendar, YouTube và OTP Vault; xóa bỏ `/yt-connect`, modal và endpoint YouTube OAuth riêng.

### 2. Chống tràn giới hạn 100 Refresh Token & Cổng Web UI OAuth
- Kiểm tra sức khỏe token bằng `grant_type=refresh_token` trước khi bật `prompt=consent`, và tự động gọi `POST https://oauth2.googleapis.com/revoke` thu hồi toàn bộ token cũ ngay trước khi lưu token mới (chỉ sau khi đổi `code` thành công).
- Bổ sung cổng Web UI `/oauth/google` (+ `/oauth/google/callback`, `/oauth/google/manual`, `/oauth/google/status`) và cấu hình Nginx riêng cho `google-connect.stephen.id.vn`.

---

## Lịch sử các bản gần đây (`v1.6.0` – `v1.7.3`)
- **`v1.7.3`**: Tiêu đề thông báo Discord ngoài màn hình khóa (Kiểu 1, không tiền tố `-# `) cho toàn bộ 6 luồng Rich Embed + `Timestamp` UTC tự động; đệm dòng tiêu đề khi streaming trên `picoclaw` và không ping lại ở các chunk sau. Xem `releases/v1.7.3.md`.
- **`v1.7.2`**: Thông báo đếm số đỏ `🔴 1` (`-# <@ownerID>`), chuyển 6 cảnh báo sang Native Rich Embed Cards, thiết kế lại `/quota` Mobile-First (`by_account` + `summary`) và chuyển slash ack sang `ephemeral`. Xem `releases/v1.7.2.md`.
- **`v1.7.1`**: Gộp model dùng chung quota pool 9Router, bỏ tiền tố `[FXZ harness]` và `[OK]/[WARN]/[ERR]`, mở khóa emoji tự nhiên, chuyển mẫu sang Fallback-Only. Xem `releases/v1.7.1.md`.
- **`v1.7.0`**: Đồng bộ YouTube → WaveLink chia chunk 10 video (`yt_playlist_chunks`, chỉ bật `skip=1` khi đủ 10/10); MemoStack chia chunk 10 ghi chú theo thư mục/tag/tên (`NoteChunk`, `/api/notes/chunks/*`, `memo_chunks`, `memo_merge_notes`). Xem `releases/v1.7.0.md`.
- **`v1.6.2`**: Lưu khóa riêng `AGE-SECRET-KEY-1...` mã hóa AES-256-GCM trong `vault.enc` (`--import-backup-key-stdin`), kiểm thử backup & khôi phục 3 hệ thống thực tế. Xem `releases/v1.6.2.md`.
- **`v1.6.1`**: Khôi phục backup 3 hệ thống từ Discord không cần gõ lệnh qua `/backup-list`, `/backup-set-key`, `/backup-restore` với xác thực Gmail OTP 6 số + tài liệu khôi phục nhanh Windows `--key-stdin`. Xem `releases/v1.6.1.md`.
- **`v1.6.0`**: Tối ưu chống mất điện đột ngột (Harness-first boot order), Host Nginx `:80` gộp 1 cửa reverse proxy cho 4 domain `*.stephen.id.vn`, hợp nhất 1 container `homeserver-watchtower`, dọn service/container thừa. Xem `releases/v1.6.0.md`.
- **`v1.5.9` và trước đó**: Xem `releases/v1.4.0.md` → `releases/v1.5.9.md`.
