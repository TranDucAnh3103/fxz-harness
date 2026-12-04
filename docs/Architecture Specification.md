# Personal AI Agent & Notification Hub (Go Architecture Specification)

## 1. Tổng quan hệ thống

Hệ thống là một tác nhân tự động hóa cá nhân (Personal AI Agent) được viết hoàn toàn bằng ngôn ngữ Go (Golang), thiết kế để vận hành liên tục (24/7) trên phần cứng máy chủ tại gia (Homeserver) có giới hạn nghiêm ngặt về bộ nhớ và năng lực tính toán.

Hệ thống hoạt động theo mô hình điều phối trung tâm (Orchestrator): toàn bộ tác vụ suy luận ngôn ngữ (LLM) được đẩy ra ngoài thông qua cổng định tuyến API (9Router), trong khi máy chủ cục bộ chỉ đảm nhiệm việc duy trì kết nối WebSocket với Discord, thực thi lịch trình (Cron), tiếp nhận Webhook và gọi các công cụ mở rộng thông qua giao thức MCP (Model Context Protocol).

### Các chức năng cốt lõi
* **Tổng hợp dữ liệu định kỳ (Scheduled Pull):** Tự động kích hoạt theo lịch trình để truy xuất danh sách công việc trong ngày từ Jira và thời khóa biểu từ Lark, chuẩn hóa dữ liệu và gửi bản tóm tắt qua Discord.
* **Xử lý sự kiện thời gian thực (Event-Driven Push):** Lắng nghe HTTP Webhook từ Git (GitHub/GitLab) khi có Pull Request (PR) mới được tạo hoặc yêu cầu đánh giá (review), truy xuất nội dung thay đổi (diff), phân tích tóm tắt và gửi cảnh báo tức thì lên Discord.
* **Truy vấn tương tác hai chiều (Interactive Query):** Tiếp nhận lệnh và câu hỏi trực tiếp từ người dùng qua Discord để kiểm tra trạng thái công việc, lịch trình hoặc thông số vận hành của máy chủ.

---

## 2. Ràng buộc phần cứng và Môi trường triển khai

Kiến trúc phần mềm được tối ưu hóa dựa trên thông số thực tế của máy chủ đích:
* **Phần cứng:** Acer Aspire 5733Z (Headless)
* **Vi xử lý (CPU):** Intel Pentium P6200 (2 nhân vật lý, xung nhịp 2.13 GHz, kiến trúc x86_64)
* **Bộ nhớ vật lý (RAM):** 3.51 GiB (Ngân sách bộ nhớ mục tiêu cho toàn bộ tiến trình Agent và các MCP Server con: dưới 100 MiB)
* **Lưu trữ:** 264 GiB trống (Hỗ trợ cấu hình Swapfile dự phòng tràn bộ nhớ)
* **Hệ điều hành:** Ubuntu 24.04 LTS (Quản lý tiến trình qua `systemd`)
* **Hạ tầng mạng:** Tailscale (truy cập quản trị nội bộ) và Cloudflare Tunnel (tiếp nhận lưu lượng Webhook công khai từ bên ngoài mà không mở cổng router)[cite: 1]

### Nguyên tắc thiết kế bắt buộc
1. **Không sử dụng container hóa nặng (Docker) cho lớp Agent:** Chạy trực tiếp dưới dạng tệp thực thi nhị phân tĩnh (static binary) để loại bỏ chi phí bộ nhớ của runtime ảo hóa.
2. **Không sử dụng Vector Database cục bộ:** Thay thế bằng SQLite để lưu trữ ngữ cảnh ngắn hạn và trạng thái chống trùng lặp dữ liệu, tránh tiêu tốn hàng trăm MB RAM cho các tiến trình lập chỉ mục vector.
3. **Tiền xử lý dữ liệu tại lớp MCP (Pre-filtering):** Dữ liệu JSON trả về từ Jira, Lark và Git phải được bóc tách, loại bỏ siêu dữ liệu (metadata) dư thừa tại MCP Server trước khi đưa vào ngữ cảnh của LLM nhằm giảm độ trễ và chi phí token.

---

## 3. Kiến trúc hệ thống (System Architecture)

```text
                       +--------------------------------------+
                       |          EXTERNAL SERVICES           |
                       |  - 9Router (OpenAI-Compatible API)   |
                       |  - Jira REST API                     |
                       |  - Lark Open API (Calendar/Bitable)  |
                       |  - GitHub / GitLab (API & Webhooks)  |
                       +----------^------------------+--------+
                                  |                  | (HTTP POST: PR Event)
                                  | (HTTPS / REST)   v
+--------------+       +----------┴------------------┴--------+
|              |  WS   |         GO AGENT HARNESS             |
|   Discord    |<----->|  - Discord Gateway & Webhook Client  |
| (User / Bot) |       |  - ReAct Loop & Tool Dispatcher      |
+--------------+       |  - Cron Scheduler & Webhook Receiver |
                       |  - SQLite Store (Memory & Dedup)     |
                       +------------------^-------------------+
                                          | (JSON-RPC 2.0 over stdio)
                       +------------------┴-------------------+
                       |         MCP SERVERS (Go Binaries)    |
                       |  1. mcp-jira      (Jira JQL Query)   |
                       |  2. mcp-lark      (Lark Schedule)    |
                       |  3. mcp-git-sys   (PR Diff & Vitals) |
                       +--------------------------------------+