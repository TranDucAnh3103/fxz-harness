# 06. Thiết kế Cơ sở dữ liệu SQLite, Migrations & Chống trùng lặp

Theo nguyên tắc thiết kế bắt buộc, hệ thống **không sử dụng Vector Database cục bộ** mà sử dụng **SQLite** (driver Pure Go `modernc.org/sqlite`) cho cả bộ nhớ ngắn hạn (short-term memory), chống trùng lặp sự kiện Webhook (idempotency) và hàng đợi gửi thông báo dự phòng (outbox).

---

## 1. Cấu hình Connection Pool & SQLite PRAGMA (Tối ưu cho RAM & 24/7)

Vì `harness-agent` chạy liên tục và ghi song song từ Cron, Webhook Queue và Discord Gateway, cần cấu hình SQLite cẩn thận để vừa tránh lỗi `SQLITE_BUSY` vừa giữ mức tiêu thụ RAM cực thấp:

* **Connection Pool (`*sql.DB`):**
  * `db.SetMaxOpenConns(1)` cho kết nối ghi (hoặc tách `writeDB` với `MaxOpenConns(1)` và `readDB` với `MaxOpenConns(2)`). Với lưu lượng cá nhân của 1 user, dùng **1 pool duy nhất với `SetMaxOpenConns(1)` ở chế độ WAL** là đơn giản nhất, triệt tiêu hoàn toàn `SQLITE_BUSY` do tranh chấp ghi nội bộ mà độ trễ chỉ tính bằng micro-giây!
* **Các `PRAGMA` bắt buộc thực thi ngay khi mở kết nối:**

```sql
PRAGMA journal_mode = WAL;          -- Cho phép đọc không chặn ghi, bền vững khi mất điện
PRAGMA synchronous = NORMAL;        -- An toàn cao với WAL, giảm fsync đĩa cứng laptop
PRAGMA busy_timeout = 5000;         -- Chờ tối đa 5s nếu có lock (ví dụ lúc backup)
PRAGMA foreign_keys = ON;           -- Ép toàn vẹn khóa ngoại
PRAGMA cache_size = -4000;          -- Giới hạn page cache tối đa 4 MiB (giá trị âm = KiB)
PRAGMA mmap_size = 0;               -- QUAN TRỌNG: Tắt memory-mapped I/O để không đội RSS ảo/thực
PRAGMA temp_store = FILE;           -- Đẩy bảng tạm sort/index ra file thay vì ăn RAM
PRAGMA wal_autocheckpoint = 1000;   -- Tự động checkpoint WAL mỗi 1000 pages (~4 MB)
```

---

## 2. Lược đồ Cơ sở dữ liệu (DDL — `migrations/001_init.sql`)

```sql
-- Bảng quản lý phiên bản schema (tự chạy khi khởi động bằng //go:embed)
CREATE TABLE IF NOT EXISTS schema_migrations (
    version     INTEGER PRIMARY KEY,
    applied_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- 1. Phiên hội thoại Discord (Short-term Memory)
CREATE TABLE IF NOT EXISTS conversations (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_key TEXT NOT NULL UNIQUE, -- VD: "thread:123456" hoặc "channel:111:user:222"
    channel_id       TEXT NOT NULL,
    user_id          TEXT NOT NULL,
    summary          TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS messages (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    role            TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'system', 'tool')),
    content         TEXT NOT NULL,
    tool_name       TEXT NOT NULL DEFAULT '',
    token_estimate  INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_messages_conv_created
    ON messages(conversation_id, created_at DESC);

-- 2. Chống trùng lặp sự kiện Webhook (Idempotency & Dedup)
CREATE TABLE IF NOT EXISTS webhook_events (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    provider        TEXT NOT NULL,          -- 'github' | 'gitlab'
    delivery_id     TEXT NOT NULL,          -- X-GitHub-Delivery hoặc X-Gitlab-Event-UUID
    dedup_key       TEXT NOT NULL,          -- VD: "github:owner/repo:pr:42:sha:abc1234"
    event_type      TEXT NOT NULL,          -- 'pull_request.opened', 'pull_request.review_requested'
    repo            TEXT NOT NULL,
    pr_number       INTEGER NOT NULL DEFAULT 0,
    status          TEXT NOT NULL CHECK (status IN ('queued', 'processing', 'completed', 'failed', 'skipped')),
    error_message   TEXT NOT NULL DEFAULT '',
    received_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    processed_at    TEXT
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_webhook_delivery
    ON webhook_events(provider, delivery_id);

CREATE INDEX IF NOT EXISTS idx_webhook_dedup_key
    ON webhook_events(dedup_key, received_at DESC);

-- 3. Nhật ký thực thi Cron Scheduler
CREATE TABLE IF NOT EXISTS scheduled_runs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    job_name        TEXT NOT NULL,          -- 'morning_briefing', 'evening_wrapup', 'vitals_watchdog'
    status          TEXT NOT NULL CHECK (status IN ('running', 'success', 'fallback', 'failed')),
    summary_hash    TEXT NOT NULL DEFAULT '', -- Hash nội dung để tránh gửi lặp cảnh báo giống nhau
    duration_ms     INTEGER NOT NULL DEFAULT 0,
    error_message   TEXT NOT NULL DEFAULT '',
    started_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    finished_at     TEXT
);

CREATE INDEX IF NOT EXISTS idx_scheduled_runs_job_time
    ON scheduled_runs(job_name, started_at DESC);

-- 4. Hàng đợi Outbox gửi Discord (chống mất tin khi rớt mạng / rate-limit)
CREATE TABLE IF NOT EXISTS notification_outbox (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    channel_id      TEXT NOT NULL,
    thread_id       TEXT NOT NULL DEFAULT '',
    payload_text    TEXT NOT NULL,
    source_ref      TEXT NOT NULL DEFAULT '', -- VD: "webhook:123" hoặc "cron:morning_briefing"
    attempts        INTEGER NOT NULL DEFAULT 0,
    max_attempts    INTEGER NOT NULL DEFAULT 5,
    next_retry_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    status          TEXT NOT NULL CHECK (status IN ('pending', 'sent', 'dead')),
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    sent_at         TEXT
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending
    ON notification_outbox(status, next_retry_at)
    WHERE status = 'pending';

-- 5. Trạng thái Key-Value bền vững (VD: lưu Tunnel URLs lần trước để phát hiện đổi URL)
CREATE TABLE IF NOT EXISTS kv_state (
    key         TEXT PRIMARY KEY,
    value       TEXT NOT NULL,
    updated_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
```

---

## 3. Cơ chế Chống trùng lặp (Deduplication Logic)

Khi GitHub/GitLab gửi Webhook, có 2 tình huống gây spam Discord cần chặn tại SQLite:
1. **HTTP Retry từ GitHub/GitLab:** Cùng `delivery_id` được gửi lại do mạng chập chờn.
   * Xử lý: `INSERT INTO webhook_events (..., delivery_id, ...) ON CONFLICT(provider, delivery_id) DO NOTHING`. Nếu `RowsAffected == 0` -> trả `200 OK` ngay lập tức, không xử lý lại.
2. **Nhiều sự kiện liên tiếp cho cùng 1 commit của PR:** Ví dụ vừa `opened` vừa `review_requested` trong vòng 2 giây với cùng `head_sha`.
   * Xử lý: Kiểm tra `SELECT 1 FROM webhook_events WHERE dedup_key = ? AND status IN ('queued','processing','completed') AND received_at >= datetime('now', '-10 minutes')`. Nếu đã tồn tại -> đánh dấu `skipped` và không gọi 9Router tốn token.
3. **Chống spam cảnh báo Watchdog (`kv_state` / `scheduled_runs`):**
   * Nếu tunnel bị down hoặc RAM cao, `vitals_watchdog` lưu trạng thái cảnh báo gần nhất trong `kv_state` (ví dụ `alert:ram_high:last_sent`). Chỉ gửi nhắc lại mỗi 60 phút nếu sự cố chưa khắc phục, và gửi 1 tin `"Đã khôi phục (Resolved)"` khi trở về bình thường.

---

## 4. Chính sách Lưu trữ, Bảo trì & Sao lưu

* **Dọn dẹp tự động (`db_maintenance` lúc 03:00 hàng ngày):**
  * `DELETE FROM messages WHERE created_at < datetime('now', '-14 days')` (và xóa `conversations` rỗng).
  * `DELETE FROM webhook_events WHERE received_at < datetime('now', '-30 days')`.
  * `DELETE FROM scheduled_runs WHERE started_at < datetime('now', '-30 days')`.
  * `DELETE FROM notification_outbox WHERE status = 'sent' AND sent_at < datetime('now', '-7 days')`.
  * Chạy `PRAGMA optimize;` và `PRAGMA wal_checkpoint(TRUNCATE);` để file `.db-wal` không phình to.
* **Sao lưu an toàn (Online Backup):**
  * Dùng lệnh `sqlite3 /var/lib/harness-agent/agent.db ".backup '/var/lib/harness-agent/backups/agent-$(date +%F).db'"` (hoặc gọi `VACUUM INTO` định kỳ hàng tuần). Giữ 7 bản backup gần nhất; không dùng `cp` trực tiếp file `.db` khi tiến trình đang ghi WAL.
