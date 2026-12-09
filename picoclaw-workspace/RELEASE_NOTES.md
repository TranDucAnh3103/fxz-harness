# Release Notes — FXZ harness (`homeserver310306`)

Phiên bản hiện tại: **`v1.7.2`** (`2026-12-10`)
Host: `homeserver310306` (`NO AVX`, `GOAMD64=v1 CGO_ENABLED=0`) · Đồng bộ kênh: Discord (`Chronos` & `webhook-bridge`)

---

## Bản phát hành mới nhất: `v1.7.2`

### 1. Hiện thông báo đếm số đỏ trên kênh Discord (`🔴 1`)
- Gắn ping gọn `-# <@833694103602331688>` (với `allowed_mentions`) cho mọi thông báo tự động từ `webhook-bridge` cũng như các tin trả lời slash command, báo cáo định kỳ và câu hỏi cần Stephen xác nhận từ `picoclaw`.
- Phản hồi tạm `Đang xử lý ...` của slash command chuyển sang `ephemeral` (không còn làm loãng kênh).

### 2. Native Rich Embed Cards & Giao diện Mobile-First
- **Thẻ Rich Embed có viền màu:** Cảnh báo quota, sức khỏe VPS, khởi động lại, YouTube → WaveLink, GitHub PR và thông báo release dùng Discord Embed chuẩn, gọn gàng và dễ quét ngay trên điện thoại.
- **Thiết kế lại `/quota` (`by_account` + `summary`):** Tự động nhóm theo tài khoản (handle rút gọn), tách 2 nhóm **Cần chú ý** (`red`/`yellow`) và **Ổn định** (`ok`), loại bỏ tường chữ xám trong `>` blockquote.

---

## Lịch sử các bản gần đây (`v1.6.0` – `v1.7.1`)
- **`v1.7.1`**: Gộp model dùng chung quota pool 9Router, bỏ tiền tố `[FXZ harness]` và `[OK]/[WARN]/[ERR]`, mở khóa emoji tự nhiên, chuyển mẫu sang Fallback-Only. Xem `releases/v1.7.1.md`.
- **`v1.7.0`**: Đồng bộ YouTube → WaveLink chia chunk 10 video (`yt_playlist_chunks`, chỉ bật `skip=1` khi đủ 10/10); MemoStack chia chunk 10 ghi chú theo thư mục/tag/tên (`NoteChunk`, `/api/notes/chunks/*`, `memo_chunks`, `memo_merge_notes`). Xem `releases/v1.7.0.md`.
- **`v1.6.2`**: Lưu khóa riêng `AGE-SECRET-KEY-1...` mã hóa AES-256-GCM trong `vault.enc` (`--import-backup-key-stdin`), kiểm thử backup & khôi phục 3 hệ thống thực tế. Xem `releases/v1.6.2.md`.
- **`v1.6.1`**: Khôi phục backup 3 hệ thống từ Discord không cần gõ lệnh qua `/backup-list`, `/backup-set-key`, `/backup-restore` với xác thực Gmail OTP 6 số + tài liệu khôi phục nhanh Windows `--key-stdin`. Xem `releases/v1.6.1.md`.
- **`v1.6.0`**: Tối ưu chống mất điện đột ngột (Harness-first boot order), Host Nginx `:80` gộp 1 cửa reverse proxy cho 4 domain `*.stephen.id.vn`, hợp nhất 1 container `homeserver-watchtower`, dọn service/container thừa. Xem `releases/v1.6.0.md`.
- **`v1.5.9` và trước đó**: Xem `releases/v1.4.0.md` → `releases/v1.5.9.md`.
