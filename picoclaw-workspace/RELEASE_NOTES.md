# Release Notes — FXZ harness (`homeserver310306`)

Phiên bản hiện tại: **`v1.7.1`** (`2026-12-10`)
Host: `homeserver310306` (`NO AVX`, `GOAMD64=v1 CGO_ENABLED=0`) · Đồng bộ kênh: Discord (`Chronos` & `webhook-bridge`)

---

## Bản phát hành mới nhất: `v1.7.1`

### 1. Thông báo tự động & Quota 9Router gọn đẹp, dễ đọc
- **Gộp quota pool 9Router:** Khi các model dùng chung quota pool (cùng provider, % còn lại, giờ reset) chạm ngưỡng hoặc khi gọi `/quota` (`router_get_quota` trường `pools`), hệ thống gộp thành 1 khối duy nhất (ví dụ `Gemini 4 Carbon (3), Gemini 4 Hydrogen (4), Gemini 4 Neon (4)...`) thay vì spam 13 dòng giống hệt nhau.
- **Gỡ bỏ định dạng rườm rà:** Xóa tiền tố `[FXZ harness]`, xóa thẻ ngoặc vuông `[OK]`, `[WARN]`, `[CRIT]`, `[ERR]`, `[SKIP]` và bảng ASCII trên mọi cảnh báo tự động (`quota`, `health`, `boot`, `youtube`, `pr`, `release`). Dùng `>` blockquote gọn gàng, thân thiện mobile.
- **Mở khóa emoji tự nhiên:** Bỏ cơ chế ép xóa emoji Unicode trong PicoClaw để Chronos trình bày tự nhiên theo ngữ cảnh hoặc yêu cầu.

### 2. Mẫu mặc định chỉ là Fallback (Ưu tiên 100% yêu cầu của Stephen)
- Cập nhật `SOUL.md`, `AGENTS.md` và `skills/fxz-reports/*`:
  1. **Ưu tiên 1 (Tuyệt đối):** Yêu cầu trình bày trong tin nhắn hiện tại của Stephen (kẻ bảng, 1 câu, JSON, liệt kê chi tiết...) luôn ghi đè toàn bộ mẫu mặc định.
  2. **Ưu tiên 2:** Quy tắc đã học trong `MEMORY.md`.
  3. **Ưu tiên 3 (Fallback):** Mẫu mặc định trong `skills/fxz-reports/` chỉ dùng khi 1 & 2 không chỉ định khác.

### 3. Đồng bộ tài liệu phiên bản & `FACTS.md`
- Bổ sung đầy đủ release notes `v1.6.0` → `v1.7.1` trong `releases/` và cập nhật `FACTS.md` phản ánh đúng hạ tầng 4 Docker container (`wavelink-backend`, `memostack-api`, `memostack-db`, `homeserver-watchtower`) và Host Nginx `:80`.

---

## Lịch sử các bản gần đây (`v1.6.0` – `v1.7.0`)
- **`v1.7.0`**: Đồng bộ YouTube → WaveLink chia chunk 10 video (`yt_playlist_chunks`, chỉ bật `skip=1` khi đủ 10/10); MemoStack chia chunk 10 ghi chú theo thư mục/tag/tên (`NoteChunk`, `/api/notes/chunks/*`, `memo_chunks`, `memo_merge_notes`). Xem `releases/v1.7.0.md`.
- **`v1.6.2`**: Lưu khóa riêng `AGE-SECRET-KEY-1...` mã hóa AES-256-GCM trong `vault.enc` (`--import-backup-key-stdin`), kiểm thử backup & khôi phục 3 hệ thống thực tế. Xem `releases/v1.6.2.md`.
- **`v1.6.1`**: Khôi phục backup 3 hệ thống từ Discord không cần gõ lệnh qua `/backup-list`, `/backup-set-key`, `/backup-restore` với xác thực Gmail OTP 6 số + tài liệu khôi phục nhanh Windows `--key-stdin`. Xem `releases/v1.6.1.md`.
- **`v1.6.0`**: Tối ưu chống mất điện đột ngột (Harness-first boot order), Host Nginx `:80` gộp 1 cửa reverse proxy cho 4 domain `*.stephen.id.vn`, hợp nhất 1 container `homeserver-watchtower`, dọn service/container thừa. Xem `releases/v1.6.0.md`.
- **`v1.5.9` và trước đó**: Xem `releases/v1.4.0.md` → `releases/v1.5.9.md`.
