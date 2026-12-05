# 05. Đặc tả kỹ thuật 3 MCP Servers & Chiến lược Pre-filtering

Tài liệu này quy định giao thức giao tiếp, quản lý vòng đời tiến trình con và hợp đồng chi tiết (Tool Schemas + Quy tắc cắt gọn JSON) cho 3 MCP Server viết bằng Go: `mcp-jira`, `mcp-lark` và `mcp-git-sys`.

---

## 1. Chính sách bật/tắt, giới hạn 1–2 MCP & Giao thức `stdio`

### 1.1. Chính sách tiết kiệm RAM: Tắt mặc định & Tối đa 1–2 MCP chạy cùng lúc
Trên phần cứng `homeserver310306` (3.51 GiB RAM tổng), tuyệt đối **không** khởi chạy cùng lúc toàn bộ MCP server khi không dùng tới:
1. **Mặc định TẮT toàn bộ:** Trong `picoclaw-config.json`, cả 3 MCP (`jira`, `lark`, `git-sys`) mặc định để `enabled: false`.
2. **Bật/Tắt chủ động qua CMD (`fxz.cmd`):**
   * Dùng `fxz enable <jira|lark|git-sys>` để điền thông tin xác thực cần thiết và bật từng MCP theo nhu cầu.
   * CLI áp dụng **giới hạn tối đa 2 MCP bật đồng thời (`MAX_ACTIVE_MCPS=2`)**, hoặc dùng `fxz switch <m1> [m2]` để tắt các MCP cũ và chỉ giữ 1–2 MCP đang dùng.
3. **Nâng cấp Lazy/LRU Pool trong `fork-persional/picoclaw` (Lộ trình tối ưu runtime):**
   * PicoClaw gốc (`pkg/mcp/manager.go`) spawn toàn bộ server có `enabled: true` ngay khi khởi động Agent.
   * Để chạy tuần tự/luân phiên không cần tắt bằng tay nếu sau này dùng cả 3 MCP, nhánh custom trong `fork-persional/picoclaw` áp dụng **LRU Pool (`max_active_mcp = 2`, `idle_timeout = 300s`)**: chỉ giữ tối đa 1–2 tiến trình con đang chạy, quá 5 phút không gọi tool sẽ tự động đóng tiến trình nhàn rỗi và chỉ spawn lại khi có yêu cầu kế tiếp.

### 1.2. Giao tiếp JSON-RPC 2.0 qua `stdio`
* Host (`picoclaw`) spawn binary con (`/opt/harness-agent/current/bin/mcp-*`) với `StdinPipe`, `StdoutPipe` và `StderrPipe`.
* **Quy tắc vàng về Stream:**
  * `stdin` / `stdout`: **Chỉ dành riêng** cho JSON-RPC 2.0 (mỗi message trên 1 dòng NDJSON theo chuẩn MCP stdio transport).
  * `stderr`: Dùng cho structured logs (`slog`) của MCP server. Tuyệt đối không dùng `fmt.Println` ghi ra `os.Stdout`.
* **Handshake khi khởi động:**
  1. Gửi `initialize` (`protocolVersion`, `capabilities`, `clientInfo`).
  2. Gửi `notifications/initialized`.
  3. Gửi `tools/list` -> nạp danh sách tool + JSON Schema vào `ToolRegistry` của PicoClaw.

### 1.3. Giám sát & Cô lập bảo mật
* **Tool Call Timeout:** Mỗi lần gọi `tools/call` có deadline mặc định `15s` (tối đa `25s` cho PR diff lớn).
* **Cô lập lỗi (Fault Isolation):** Một MCP server lỗi hoặc mất mạng chỉ trả `isError: true` cho LLM, không làm treo các MCP khác hay `picoclaw`.
* **Env Filtering:** Trong `picoclaw-config.json`, mục `tools.mcp.servers.<name>.env` **chỉ truyền đúng biến môi trường của MCP đó** (ví dụ `jira` chỉ nhận `JIRA_*`, không nhận `DISCORD_BOT_TOKEN` hay `GITHUB_WEBHOOK_SECRET`).

---

## 2. MCP Server 1: `mcp-jira`

**Biến môi trường sử dụng:** `JIRA_BASE_URL`, `JIRA_EMAIL`, `JIRA_API_TOKEN`.
**Nguyên tắc Pre-filtering:** API `/rest/api/3/search/jql` của Jira Cloud trả về lượng JSON cực lớn (hàng chục `customfield_*`, `avatarUrls`, `watches`, `votes`, mô tả định dạng cây `ADF - Atlassian Document Format`). `mcp-jira` bắt buộc:
1. Truyền tham số `fields=summary,status,priority,assignee,issuetype,updated,duedate,description` ngay trong HTTP request để Jira không trả về rác ngay từ tầng mạng.
2. Parse bằng Go struct chọn lọc, chuyển `ADF` thành Plain Markdown tối giản và cắt `description` tối đa **800 ký tự** trong danh sách.

### Danh sách Tools của `mcp-jira`

| Tool Name | Tham số đầu vào (Input Schema) | Dữ liệu trả về (Compact Output) | Mục đích |
| :--- | :--- | :--- | :--- |
| `jira_get_my_issues` | `status_category` (`"todo" \| "in_progress" \| "active" \| "all"`, default `"active"`), `limit` (int, max `25`, default `15`) | Mảng `{key, summary, type, status, priority, due_date, updated, url}` | Lấy nhanh việc đang mở của bản thân cho Morning Briefing & `/jira` |
| `jira_search_jql` | `jql` (string, required), `limit` (int, max `20`, default `10`) | Mảng `{key, summary, status, priority, assignee, due_date, updated}` + `total` | Truy vấn linh hoạt khi user hỏi theo sprint, project hoặc label |
| `jira_get_issue_detail` | `issue_key` (string, required, regex `^[A-Z0-9]+-\d+$`) | `{key, summary, status, priority, assignee, reporter, due_date, description_md, recent_comments[<=5]}` | Xem chi tiết ngữ cảnh + 5 bình luận mới nhất của 1 ticket |
| `jira_add_comment` *(Write)* | `issue_key` (string), `body` (string, max `2000` chars) | `{id, created, url}` | *(Mặc định tắt/cần confirm)* Bình luận lên ticket khi được user phê duyệt |

---

## 3. MCP Server 2: `mcp-lark`

**Biến môi trường sử dụng:** `LARK_APP_ID`, `LARK_APP_SECRET`, `LARK_USER_OPEN_ID`.
**Xác thực tự động:** `mcp-lark` giữ `tenant_access_token` trong bộ nhớ, tự động gọi `POST /open-apis/auth/v3/tenant_access_token/internal` trước khi token hết hạn 5 phút (dùng `sync.Mutex` tránh gọi trùng lặp).

### Nguyên tắc Pre-filtering cho Lark
* Loại bỏ `recurrence`, `attendee_ability`, `color`, `free_busy_status`, avatar URL và các trường nội bộ của Bitable/Calendar.
* Quy đổi toàn bộ timestamp Unix giây/mili-giây sang chuỗi giờ đọc được theo `Asia/Ho_Chi_Minh` (`2026-12-04 09:30 - 10:30`) để LLM không bị tính nhầm múi giờ UTC.

### Danh sách Tools của `mcp-lark`

| Tool Name | Tham số đầu vào (Input Schema) | Dữ liệu trả về (Compact Output) | Mục đích |
| :--- | :--- | :--- | :--- |
| `lark_get_schedule` | `start_date` (`YYYY-MM-DD`), `end_date` (`YYYY-MM-DD`, tối đa 14 ngày) | Mảng `{event_id, summary, start_local, end_local, is_all_day, location, meeting_url, status}` | Lấy lịch họp/thời khóa biểu trong ngày hoặc tuần |
| `lark_list_tasks` | `completed` (bool, default `false`), `limit` (int, max `25`) | Mảng `{task_id, summary, due_local, is_completed}` | Lấy danh sách Lark Tasks cá nhân |
| `lark_query_bitable` | `app_token` (string), `table_id` (string), `filter` (string, optional), `limit` (int, max `20`) | `{fields_header[], records[{record_id, fields}]}` | Tra cứu bảng dữ liệu Bitable (nếu có dùng quản lý công việc/lịch học) |

---

## 4. MCP Server 3: `mcp-git-sys`

**Biến môi trường sử dụng:** `GITHUB_TOKEN`, `GITLAB_TOKEN`, `TUNNEL_LOG_PATHS` (JSON/CSV map các đường dẫn file log tunnel trên `homeserver310306`).

Server này gộp 2 nhóm tác vụ đọc nhẹ là **Git PR Inspection** và **Homeserver System Vitals** để tiết kiệm ~12 MiB RAM thay vì tách thành 2 binary riêng.

### 4.1. Chiến lược Smart Diff Filtering cho PR (Chống tràn RAM & Context)
Khi lấy diff của Pull Request / Merge Request từ GitHub hoặc GitLab:
1. **Bỏ qua các file nhiễu (`ignored_patterns`):** `package-lock.json`, `yarn.lock`, `pnpm-lock.yaml`, `go.sum`, `Cargo.lock`, `*.min.js`, `*.min.css`, `*.map`, `dist/*`, `vendor/*`, file nhị phân/ảnh. Với các file này chỉ giữ lại tên file và số dòng `+add/-del`.
2. **Giới hạn mỗi file:** Tối đa `120 dòng` patch/file. Nếu dài hơn -> cắt và gắn nhãn `... [truncated X lines]`.
3. **Giới hạn tổng diff:** Tối đa `12 KB` (~3,000 tokens) cho toàn bộ response của `git_get_pr_diff`. Nếu PR quá lớn, ưu tiên giữ file code nguồn (`.go`, `.ts`, `.py`, `.sql`, `.yml`) trước các file test/docs, kèm danh sách toàn bộ file đã thay đổi (`changed_files_summary`).

### 4.2. Giám sát đặc thù cho `homeserver310306`
Dựa theo cấu hình thực tế của server trong `thong_tin_home_server.txt` và `huong_dan_khoi_dong_va_tra_cuu_tunnel.txt`, các tool hệ thống đọc trực tiếp (read-only):
* CPU Load Average (`/proc/loadavg`), số core, nhiệt độ CPU nếu có (`/sys/class/thermal/thermal_zone*/temp`).
* RAM vật lý + Swap (`/proc/meminfo`) — cực kỳ quan trọng để theo dõi mức sử dụng so với 3.51 GiB RAM & 3.5 GiB Swap.
* Dung lượng đĩa `/` và `/boot` (`syscall.Statfs`).
* Trạng thái các `systemd` service trọng yếu (`systemctl is-active ...`: `harness-agent`, `tunnel-wavelink`, `tunnel-memostack`, `tunnel-nodepilot`, `hscc-api`, `mysql`, `tailscaled`).
* Trạng thái Docker container (`wavelink-backend`, `memostack-api`, `memostack-db`, `memostack-nginx`) qua `docker ps --format` (chỉ đọc, timeout 3s).
* Đọc URL Quick Tunnel mới nhất bằng cách parse regex `https://[-a-z0-9.]*\.trycloudflare\.com` từ:
  * `/home/stephen/quick-tunnel.log` (WaveLink — Port 8080)
  * `/home/stephen/memostack/quick-tunnel.log` (MemoStack — Port 8088)
  * `/home/stephen/nodepilot/quick-tunnel.log` (NodePilot — Port 17880)
  * (và tunnel của chính `harness-agent` nếu dùng Quick Tunnel)

### Danh sách Tools của `mcp-git-sys`

| Tool Name | Tham số đầu vào (Input Schema) | Dữ liệu trả về (Compact Output) | Mục đích |
| :--- | :--- | :--- | :--- |
| `git_get_pr_metadata` | `provider` (`"github" \| "gitlab"`), `repo` (`owner/repo` hoặc project ID), `pr_number` (int) | `{title, author, state, base_branch, head_branch, commits_count, additions, deletions, changed_files, url, description_short}` | Lấy thông tin tổng quan PR |
| `git_get_pr_diff` | `provider`, `repo`, `pr_number`, `max_bytes` (int, default `12000`) | `{files_summary[], filtered_diff_text, omitted_files[]}` | Lấy diff sạch đã lọc rác để LLM review/tóm tắt |
| `sys_get_vitals` | `include_services` (bool, default `true`), `include_docker` (bool, default `true`) | `{hostname, uptime, load_avg, cpu_temp_c, ram_used_mb, ram_total_mb, ram_avail_mb, swap_used_mb, disk_root_used_pct, services{}, containers{}}` | Kiểm tra sức khỏe `homeserver310306` qua Discord `/server` hoặc Watchdog |
| `sys_get_tunnel_urls` | *(không tham số)* | `{wavelink_url, memostack_url, nodepilot_url, harness_url, checked_at}` | Tra cứu nhanh các URL `trycloudflare.com` hiện hành mà không cần SSH chạy `~/get-tunnels.sh` |
