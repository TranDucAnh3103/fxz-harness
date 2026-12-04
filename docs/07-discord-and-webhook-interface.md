# 07. Giao diện Discord Bot & Bảo mật Webhook Receiver

Tài liệu này mô tả thiết kế giao tiếp hai chiều với người dùng qua **Discord** và cổng tiếp nhận **HTTP Webhook** từ GitHub/GitLab tại `127.0.0.1:8090`.

---

## 1. Thiết kế Discord Bot (`internal/channel/discord`)

### 1.1. Quyền & Gateway Intents tối thiểu
Để nhẹ kết nối và tuân thủ chính sách bảo mật của Discord, Bot sử dụng **Slash Commands (`/`)** làm luồng chính, chỉ dùng `MessageContent` intent nếu muốn hỗ trợ chat trực tiếp trong Thread hoặc `@mention` bot:
* **Gateway Intents:** `IntentGuilds | IntentGuildMessages | IntentDirectMessages | IntentMessageContent` *(có thể bỏ `IntentMessageContent` nếu chỉ dùng 100% Slash Command + DM)*.
* **Kiểm soát truy cập (RBAC - Allowlist):**
  * Mọi interaction (Slash Command, Button) hoặc tin nhắn đều phải qua `auth.IsAllowedUser(userID)` kiểm tra khớp với danh sách `DISCORD_OWNER_IDS`.
  * Nếu người lạ trên server chung bấm lệnh -> trả về tin nhắn ephemeral `"Bạn không có quyền điều khiển Agent này."` và ghi log cảnh báo bảo mật.

### 1.2. Danh sách Slash Commands

| Lệnh | Tham số | Hành vi xử lý | Gọi LLM? |
| :--- | :--- | :--- | :--- |
| `/ask` | `question` (string, required) | Hỏi tự do bằng ngôn ngữ tự nhiên (ví dụ: *"Hôm nay tôi có họp gì và ticket Jira nào ưu tiên cao?"*). Tạo Thread mới nếu ở kênh chính để giữ cuộc hội thoại gọn gàng. | **Có** (ReAct Loop) |
| `/briefing` | `mode` (`morning \| evening`, optional) | Kích hoạt thủ công bản tin tổng hợp Jira + Lark ngay lập tức. | **Có** (Workflow) |
| `/jira` | `filter` (`my \| sprint \| key`, optional) | Truy vấn nhanh danh sách việc Jira qua `mcp-jira`. Nếu truyền key (`PROJ-123`) sẽ tóm tắt chi tiết ticket. | Tùy chọn (nhanh hoặc thô) |
| `/schedule` | `range` (`today \| tomorrow \| week`) | Gọi `mcp-lark` lấy lịch trình theo khoảng ngày và hiển thị dạng Embed sạch đẹp. | Không / Tùy chọn |
| `/server` | *(không)* | Gọi `mcp-git-sys` (`sys_get_vitals`) báo cáo CPU load, RAM/Swap, Disk, trạng thái WaveLink/MemoStack/NodePilot. | **Không** (trả tức thì `< 1s`) |
| `/tunnels` | *(không)* | Gọi `mcp-git-sys` (`sys_get_tunnel_urls`) in ra các URL `trycloudflare.com` hiện tại của WaveLink, MemoStack, NodePilot. | **Không** (trả tức thì `< 50ms`) |
| `/reset` | *(không)* | Xóa short-term memory của channel/thread hiện tại trong SQLite. | **Không** |

### 1.3. Xử lý giới hạn của Discord API
* **Thời hạn 3 giây của Slash Command:** Discord yêu cầu Bot phản hồi interaction trong vòng `3 giây`. Vì ReAct Loop gọi 9Router + MCP có thể mất `3–15 giây`, handler **bắt buộc** gọi `InteractionRespond` với `InteractionResponseDeferredChannelMessageWithSource` ngay trong `100ms` đầu tiên (hiển thị *"Agent is thinking..."*), sau đó cập nhật kết quả bằng `InteractionResponseEdit`.
* **Giới hạn 2000 ký tự / tin nhắn (hoặc 4096 cho Embed Description):**
  * `formatter.go` tự động chia nhỏ phản hồi dài theo ranh giới đoạn văn (`\n\n`) hoặc khối code (` ``` `), không bao giờ cắt ngang một code block hay giữa ký tự UTF-8 tiếng Việt.
* **Rate-limit & Mất mạng tạm thời:** Tin nhắn thông báo chủ động (từ Cron hoặc Webhook) đi qua `notification_outbox` trong SQLite; nếu gửi Discord thất bại, outbox worker tự động retry theo lịch backoff.

---

## 2. Thiết kế HTTP Webhook & Health Server (`internal/webhook`)

HTTP server nội bộ chạy bằng `net/http` chuẩn của Go, bind **duy nhất trên loopback** `127.0.0.1:8090` (tuyệt đối không bind `0.0.0.0:8090` để không lộ thẳng ra mạng LAN/Wi-Fi). Lưu lượng từ Internet chỉ đi vào qua **Cloudflare Tunnel**.

### 2.1. Bảng Endpoints

| Method & Path | Đối tượng gọi | Mục đích |
| :--- | :--- | :--- |
| `POST /webhooks/github` | Cloudflare Tunnel (từ GitHub) | Nhận sự kiện PR (`opened`, `synchronize`, `reopened`, `ready_for_review`, `review_requested`) |
| `POST /webhooks/gitlab` | Cloudflare Tunnel (từ GitLab) | Nhận sự kiện Merge Request (`open`, `update`, `reopen`) |
| `GET /healthz` | `systemd`, CI/CD deploy script, Tailscale | Liveness check (`200 OK` JSON: uptime, version, SQLite ping, MCP child status) |
| `GET /readyz` | CI/CD smoke test | Readiness check (`200 OK` chỉ khi Discord WS đã connected & 3 MCP servers sẵn sàng) |
| `GET /metrics` | Admin qua SSH/Tailscale (`127.0.0.1:8090/metrics`) | Trả JSON gọn nhẹ: RSS RAM hiện tại, Goroutines, SQLite DB size, số webhook đã xử lý, trạng thái 9Router circuit breaker |

### 2.2. Quy trình bảo mật & xử lý Webhook (`< 50ms` response)

```mermaid
sequenceDiagram
    participant GH as GitHub / GitLab
    participant CF as Cloudflare Tunnel
    participant WH as HTTP Server (127.0.0.1:8090)
    participant DB as SQLite (Dedup)
    participant Q as Bounded Worker Queue (cap=32)

    GH->>CF: POST /webhooks/github + X-Hub-Signature-256
    CF->>WH: Forward HTTP tới localhost:8090
    WH->>WH: LimitReader (<= 1 MiB) + Verify HMAC-SHA256 (ConstantTimeCompare)
    alt Chữ ký sai / Header thiếu
        WH-->>GH: 401 Unauthorized
    else Event không quan tâm (vd: star, fork, closed PR)
        WH-->>GH: 200 OK (ignored)
    else Hợp lệ
        WH->>DB: Insert delivery_id & check dedup_key (10m window)
        alt Đã xử lý trước đó
            WH-->>GH: 200 OK (deduplicated)
        else Sự kiện mới
            WH->>Q: Enqueue job (non-blocking)
            alt Queue đầy (32/32)
                WH-->>GH: 503 Service Unavailable (GitHub tự retry sau)
            else Thành công
                WH-->>GH: 202 Accepted (< 50ms)
            end
        end
    end
```

### 2.3. Chi tiết xác thực chữ ký (Signature Verification)
* **GitHub:** Đọc header `X-Hub-Signature-256` (dạng `sha256=<hex>`). Tính HMAC-SHA256 trên **raw request body bytes** với `GITHUB_WEBHOOK_SECRET`, dùng `hmac.Equal` (constant-time) để so sánh, chống timing attack.
* **GitLab:** Đọc header `X-Gitlab-Token`, so sánh constant-time (`subtle.ConstantTimeCompare`) với `GITLAB_WEBHOOK_TOKEN`.
* **Chống cạn kiệt bộ nhớ (DoS Body Size):** Luôn đọc body qua `http.MaxBytesReader(w, r.Body, 1<<20)` (tối đa `1 MiB`). Webhook payload lớn hơn `1 MiB` bị từ chối ngay với `413 Request Entity Too Large`.

### 2.4. Nội dung cảnh báo PR gửi lên Discord
Sau khi worker gọi `mcp-git-sys` (`git_get_pr_metadata` + `git_get_pr_diff`) và gửi qua 9Router phân tích, thông báo gửi lên Discord dưới dạng Rich Embed gồm:
1. **Tiêu đề & Link PR:** `[Repo] PR #42: Tên PR` (kèm tác giả, nhánh `head -> base`, số file thay đổi `+add / -del`).
2. **Tóm tắt thay đổi (3–5 gạch đầu dòng):** Mục đích chính của PR.
3. **Điểm cần chú ý khi Review (Risk & Edge Cases):** Các lỗi tiềm ẩn (thiếu xử lý lỗi, SQL query chưa index, rò rỉ secret, thay đổi breaking API...).
4. **Danh sách file bị bỏ qua/cắt gọn (nếu có):** Minh bạch cho người review biết phần nào chưa được LLM đọc hết (ví dụ `go.sum`, file lock).
