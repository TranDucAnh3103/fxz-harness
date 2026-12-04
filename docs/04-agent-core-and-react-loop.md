# 04. Thiết kế Lõi Agent Harness, ReAct Loop & Lập lịch

Tài liệu này mô tả chi tiết luồng điều phối bên trong tiến trình `harness-agent`: cách kết nối với **9Router**, cơ chế **ReAct Loop** (Reason + Act), quản lý ngữ cảnh ngắn hạn trong ngân sách RAM nhỏ, bộ lập lịch Cron và giới hạn đồng thời cho CPU 2 nhân.

---

## 1. Ba luồng thực thi chính (Execution Modes)

Mọi yêu cầu đi vào lõi `Agent Orchestrator` đều quy về 3 chế độ xử lý chuẩn hóa (`internal/agent`):

| Luồng | Nguồn kích hoạt | Mục tiêu | Model Tier khuyến nghị qua 9Router |
| :--- | :--- | :--- | :--- |
| **1. Scheduled Pull** | `robfig/cron` (08:00, 18:30, Watchdog 15m) | Kéo Jira + Lark -> tổng hợp lịch trình & việc cần làm trong ngày -> đẩy lên Discord | `fast` (nhanh, tiết kiệm token cho tóm tắt có cấu trúc) |
| **2. Event-Driven Push** | HTTP Webhook (`POST /webhooks/github`, `/gitlab`) | Kiểm tra dedup -> gọi `mcp-git-sys` lấy diff đã cắt gọn -> phân tích rủi ro PR -> cảnh báo Discord | `fast` cho PR nhỏ (`< 300` dòng diff); `smart` cho PR lớn/phức tạp |
| **3. Interactive Query** | Discord Slash Command / `@mention` / Thread reply | Đọc ngữ cảnh hội thoại gần nhất từ SQLite -> ReAct Loop gọi nhiều MCP tools nối tiếp -> trả lời người dùng | `smart` (suy luận đa bước chính xác, chọn tool chuẩn) |

---

## 2. Kiến trúc ReAct Loop & Guardrails

Vòng lặp ReAct (`internal/agent/orchestrator.go`) cho phép LLM tự quyết định gọi MCP tools nhiều lần cho đến khi đủ thông tin trả lời, nhưng bị kẹp bởi các chốt an toàn cứng để tránh treo tiến trình hoặc đốt vô hạn token.

```mermaid
flowchart TD
    A["Nhận Trigger (Discord / Webhook / Cron)"] --> B["Build Context (System Prompt + Memory SQLite + Tool Schemas)"]
    B --> C{"Iter <= MaxIterations (6) & Context < Deadline?"}
    C -- Không --> Z["Trả fallback summary + cảnh báo vượt giới hạn bước"]
    C -- Có --> D["Gọi 9Router /v1/chat/completions"]
    D -- Lỗi / Circuit Open --> E["Fallback: Trả dữ liệu thô đã format hoặc thông báo lỗi"]
    D -- Có Tool Calls --> F{"Kiểm tra Tool Policy & Loop Guard"}
    F -- Tool ghi dữ liệu khi chưa confirm --> G["Chặn thực thi, yêu cầu User xác nhận qua Discord"]
    F -- Lặp lại y hệt call trước --> H["Ép LLM tổng hợp từ dữ liệu đã có"]
    F -- Hợp lệ --> I["MCP Router gọi đúng Binary qua stdio (Timeout 15s)"]
    I --> J["Append Observation (truncated) vào Messages"]
    J --> C
    D -- Final Text Answer --> K["Lưu lượt hội thoại vào SQLite & Gửi qua Discord"]
```

### Các chốt an toàn bắt buộc (Guardrails)
1. **`MaxIterations = 6`:** Chặn vòng lặp vô hạn nếu LLM gọi đi gọi lại một tool không ra kết quả.
2. **Duplicate Tool Call Guard:** Nếu LLM gọi lại đúng cặp `(tool_name, normalized_args)` đã gọi trong cùng lượt chạy, Orchestrator không chạy lại tool mà trả về thông báo `"Duplicate tool call detected; use previous observation to answer."`.
3. **Token / Byte Budget mỗi Observation:** Dù MCP Server đã pre-filter, Orchestrator vẫn kiểm tra kích thước chuỗi kết quả trước khi nhét vào prompt (giới hạn cứng `<= 16 KB` cho mỗi tool output và tổng context gửi 9Router `<= 48 KB`) để tránh OOM và quá hạn context window.
4. **Read-Only Default cho Write Tools:** Các tool có khả năng thay đổi trạng thái bên ngoài (ví dụ `jira_add_comment`, `git_post_review_comment`) phải gắn cờ `RequiresConfirmation: true`. Ở giai đoạn MVP, nên tắt hoàn toàn hoặc chỉ trả về bản nháp trên Discord kèm nút xác nhận.

---

## 3. Tích hợp 9Router (LLM Gateway Client)

`harness-agent` không gọi trực tiếp từng nhà cung cấp (OpenAI, Anthropic, Google) mà đi qua **9Router** thông qua chuẩn OpenAI Chat Completions API (`POST {LLM_BASE_URL}/chat/completions`).

### Thiết kế `internal/llm/client.go`
* **Hỗ trợ Tool Calling chuẩn OpenAI:** Truyền danh sách `tools` (type `function`) được convert động từ `tools/list` của các MCP Server lúc khởi động.
* **Model Tier Routing:**
  * `ModelFast` (`LLM_MODEL_FAST`): dùng cho Scheduled Briefing, PR diff nhỏ, tóm tắt log.
  * `ModelSmart` (`LLM_MODEL_SMART`): dùng cho `/ask`, câu hỏi đa bước liên kết Jira + Lark + Server vitals.
* **Retry Policy:** Tối đa 3 lần thử cho các mã lỗi tạm thời (`429 Too Many Requests`, `500`, `502`, `503`, `504` hoặc `net.Error` timeout). Sử dụng Exponential Backoff + Jitter (`1s -> 2s -> 4s`), tôn trọng header `Retry-After` nếu 9Router trả về.
* **Circuit Breaker (`circuit_breaker.go`):**
  * Nếu 9Router lỗi liên tiếp **5 lần** trong vòng 2 phút -> chuyển sang trạng thái `OPEN` trong **60 giây**.
  * Trong thời gian `OPEN`, không spam request ra ngoài:
    * Với Scheduled Pull: vẫn gọi `mcp-jira` / `mcp-lark` lấy dữ liệu đã lọc và gửi dạng **bản tin cấu trúc thô (Fallback Template)** lên Discord kèm chú thích `"[9Router tạm gián đoạn - Hiển thị dữ liệu thô]"`.
    * Với `/ask`: báo ngay cho người dùng trên Discord là LLM Gateway đang bảo trì/mất kết nối.

---

## 4. Quản lý Ngữ cảnh & Short-term Memory

Thay vì dùng Vector DB (ngốn hàng trăm MB RAM), hệ thống quản lý trí nhớ theo **Thread/Channel Sliding Window** trong SQLite:

1. **Scope khóa hội thoại (`conversation_key`):**
   * Nếu hỏi trong một Discord Thread: khóa là `thread:<thread_id>`.
   * Nếu hỏi ở kênh chính hoặc DM: khóa là `channel:<channel_id>:user:<user_id>`.
2. **Dung lượng nạp vào Prompt:** Chỉ `SELECT` tối đa **10 tin nhắn gần nhất** (trong vòng 2 giờ qua) của `conversation_key` đó.
3. **Lệnh xóa ngữ cảnh (`/clear` hoặc `/reset`):** Người dùng có thể xóa nhanh lịch sử phiên hiện tại trên Discord khi chuyển chủ đề để tiết kiệm token và tránh nhiễu ngữ cảnh cũ.
4. **Dữ liệu hệ thống trong System Prompt:** Mỗi lượt gọi luôn đính kèm thời gian thực tại múi giờ `Asia/Ho_Chi_Minh` (ví dụ: `Current time: 2026-12-04 08:00:00 +07:00 (Friday)`) để LLM tính toán chính xác các truy vấn `"hôm nay"`, `"tuần này"`, `"ngày mai"` khi gọi JQL hoặc Lark Calendar.

---

## 5. Bộ lập lịch Cron (`internal/scheduler/cron.go`)

Sử dụng `github.com/robfig/cron/v3` cấu hình `cron.WithLocation(time.LoadLocation("Asia/Ho_Chi_Minh"))` và wrapper `cron.SkipIfStillRunning` (chống chồng chéo job nếu server xử lý chậm).

### Các Job mặc định

| Job ID | Biểu thức Cron mặc định | Mô tả nghiệp vụ | Chiến lược khi lỗi |
| :--- | :--- | :--- | :--- |
| `morning_briefing` | `0 8 * * 1-5` | 08:00 sáng T2–T6: Gọi `jira_get_my_issues` + `lark_get_schedule` (trong ngày) -> LLM tổng hợp -> gửi Discord | Ghi `scheduled_runs`, thử lại 1 lần sau 5 phút; nếu 9Router sập thì gửi template thô |
| `evening_wrapup` | `30 18 * * 1-5` | 18:30 tối T2–T6: Tổng kết task đã xong/còn tồn trong ngày & nhắc lịch sáng mai | Tương tự `morning_briefing` |
| `vitals_watchdog` | `*/15 * * * *` | Không gọi LLM! Chỉ gọi trực tiếp `mcp-git-sys` (`sys_get_vitals`, `sys_get_tunnel_urls`) kiểm tra ngưỡng | Chỉ gửi cảnh báo Discord khi phát hiện bất thường: RAM khả dụng `< 300 MiB`, Swap dùng `> 1.5 GiB`, Disk `/` `> 85%`, hoặc có service/tunnel bị `down` / đổi URL |
| `db_maintenance` | `0 3 * * *` | 03:00 sáng hàng ngày: Xóa lịch sử hội thoại cũ hơn `retention_days`, xóa `webhook_events` cũ hơn 30 ngày, chạy `PRAGMA optimize` | Log lỗi ra `journald` |

> [!NOTE]
> `vitals_watchdog` chạy định kỳ mỗi 15 phút **hoàn toàn không gọi 9Router**, tiêu tốn ~0 token LLM và < 5 ms CPU, giúp phát hiện sớm sự cố trên `homeserver310306` (như tắt nguồn đột ngột, tunnel bị rớt hoặc container WaveLink/MemoStack dừng).

---

## 6. Kiểm soát đồng thời (Concurrency & Backpressure)

Vì Intel Pentium P6200 chỉ có **2 nhân / 2 luồng** và chạy chung với MySQL, MongoDB 4.4, Node.js/backend của các dự án khác:
* **Bounded Worker Pool (`max_concurrent_jobs = 2`):** Toàn bộ tác vụ gọi LLM (từ Discord hoặc Webhook Queue) đi qua một semaphore/worker pool tối đa 2 worker chạy song song.
* **Ưu tiên Interactive hơn Webhook:** Nếu cần tối ưu UX, có thể tách 1 lane cho Discord Interactive và 1 lane cho Webhook/Cron (tổng vẫn <= 2) để khi có bão commit/PR, lệnh hỏi tay của bạn trên Discord không bị xếp hàng chờ quá lâu.
* **Backpressure ở Webhook Queue:** Hàng đợi nội bộ tối đa 32 sự kiện; quá tải trả về `503 Service Unavailable` để GitHub tự retry sau thay vì phình RAM.
