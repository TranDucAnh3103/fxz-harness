# Release Notes — FXZ harness (`homeserver310306`)

Phiên bản hiện tại: **`v1.7.3`** (`2026-12-13`)
Host: `homeserver310306` (`NO AVX`, `GOAMD64=v1 CGO_ENABLED=0`) · Đồng bộ kênh: Discord (`Chronos` & `webhook-bridge`)

---

## Bản phát hành mới nhất: `v1.7.3`

### 1. Tiêu đề Thông báo Discord ngoài màn hình (Kiểu 1) & Embed Timestamp
- `webhook-bridge` hiển thị dòng tóm tắt sạch không tiền tố `-# ` đặt trước `<@833694103602331688>` (`NotificationPreview`, lọc markdown, tối đa `120` ký tự, tự fallback từ `Title`/`Description`) trên toàn bộ 6 luồng Rich Embed (`quota`, `health`, `boot`, `pr`/webhook, `youtube`, release), kèm `Timestamp` UTC RFC3339 tự động.

### 2. Streaming Thông minh & Không Spam Ping trên `picoclaw`
- Đệm dòng tiêu đề đầu tiên (`\n` >= `20` ký tự hoặc >= `60` ký tự) trước khi gửi tin streaming đầu tiên; `chunks[1:]` không ping lại owner và loại bỏ dòng trống đầu tin trong `ensureOwnerPing`.

---

## Lịch sử các bản gần đây (`v1.6.0` – `v1.7.2`)
- **`v1.7.2`**: Thông báo đếm số đỏ `🔴 1` (`-# <@ownerID>`), chuyển 6 cảnh báo sang Native Rich Embed Cards, thiết kế lại `/quota` Mobile-First (`by_account` + `summary`) và chuyển slash ack sang `ephemeral`. Xem `releases/v1.7.2.md`.
- **`v1.7.1`**: Gộp model dùng chung quota pool 9Router, bỏ tiền tố `[FXZ harness]` và `[OK]/[WARN]/[ERR]`, mở khóa emoji tự nhiên, chuyển mẫu sang Fallback-Only. Xem `releases/v1.7.1.md`.
- **`v1.7.0`**: Đồng bộ YouTube → WaveLink chia chunk 10 video (`yt_playlist_chunks`, chỉ bật `skip=1` khi đủ 10/10); MemoStack chia chunk 10 ghi chú theo thư mục/tag/tên (`NoteChunk`, `/api/notes/chunks/*`, `memo_chunks`, `memo_merge_notes`). Xem `releases/v1.7.0.md`.
- **`v1.6.2`**: Lưu khóa riêng `AGE-SECRET-KEY-1...` mã hóa AES-256-GCM trong `vault.enc` (`--import-backup-key-stdin`), kiểm thử backup & khôi phục 3 hệ thống thực tế. Xem `releases/v1.6.2.md`.
- **`v1.6.1`**: Khôi phục backup 3 hệ thống từ Discord không cần gõ lệnh qua `/backup-list`, `/backup-set-key`, `/backup-restore` với xác thực Gmail OTP 6 số + tài liệu khôi phục nhanh Windows `--key-stdin`. Xem `releases/v1.6.1.md`.
- **`v1.6.0`**: Tối ưu chống mất điện đột ngột (Harness-first boot order), Host Nginx `:80` gộp 1 cửa reverse proxy cho 4 domain `*.stephen.id.vn`, hợp nhất 1 container `homeserver-watchtower`, dọn service/container thừa. Xem `releases/v1.6.0.md`.
- **`v1.5.9` và trước đó**: Xem `releases/v1.4.0.md` → `releases/v1.5.9.md`.
