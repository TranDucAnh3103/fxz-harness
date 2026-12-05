# 08. Triển khai trên Homeserver (`homeserver310306`), Systemd & Cloudflare Tunnel

Tài liệu này hướng dẫn cấu hình hạ tầng thực tế trên máy chủ **Acer Aspire 5733Z (`homeserver310306`)** chạy **Ubuntu 24.04.5 LTS** để vận hành `harness-agent` 24/7 không xung đột với các dự án đang chạy (WaveLink, MemoStack, NodePilot).

---

## 1. Ma trận phân bổ cổng cập nhật (Port Allocation Matrix)

Dựa trên bảng cổng hiện tại trong `thong_tin_home_server.txt` và `huong_dan_khoi_dong_va_tra_cuu_tunnel.txt`, toàn bộ cụm dịch vụ `harness-agent` (`9router-go`, `picoclaw`, `webhook-bridge`) chỉ bind trên loopback `127.0.0.1` tại các cổng riêng biệt:

| Cổng (Port) | Giao thức | Bind Address | Dịch vụ / Tiến trình | Trạng thái mặc định |
| :--- | :--- | :--- | :--- | :--- |
| `22` | TCP | `0.0.0.0` (chặn qua Tailscale/SSH Key) | OpenSSH Server | Đang chạy |
| `80` | TCP | `0.0.0.0` | Nginx System (Host) | Đang chạy |
| `3306`, `33060` | TCP | `127.0.0.1` / host | MySQL Server (Native) | Đang chạy (WaveLink) |
| `8080` | TCP | Host | `wavelink-backend` (Docker) | Đang chạy (`tunnel-wavelink`) |
| `8088` | TCP | `127.0.0.1` | `memostack-nginx` (Docker) -> `:5000` | Đang chạy (`tunnel-memostack`) |
| `17880` | TCP | `127.0.0.1` | `hscc-api.service` (Native NodePilot) | Đang chạy (`tunnel-nodepilot`) |
| **`8090`** *(MỚI)* | **TCP** | **`127.0.0.1`** | **`webhook-bridge.service` (Native Go)** | **Tắt mặc định** (`fxz enable webhook` để bật) |
| **`18790`** *(MỚI)* | **TCP** | **`127.0.0.1`** | **`picoclaw.service` (Native Go)** | **Bật** (Discord Bot + ReAct + 1–2 MCP) |
| **`20128`** *(MỚI)* | **TCP** | **`127.0.0.1`** | **`9router.service` (`9router-go` Native Go)** | **Bật** (LLM Gateway + Dashboard qua SSH) |
| `41641` | UDP | `0.0.0.0` | Tailscale Daemon (`tailscale0`) | IP cố định `100.123.94.61` |

---

## 2. Cấu trúc thư mục hợp nhất trên Server (`/opt/harness-agent/`)

Toàn bộ binary, cấu hình, secret, dữ liệu runtime (`9router-go`, `picoclaw`, `webhook-bridge`, 3 MCP servers) và backup được **gom chung hoàn toàn trong 1 thư mục duy nhất `/opt/harness-agent/`** với cơ chế **atomic symlink** phục vụ rollback tức thì:

```text
/opt/harness-agent/
├── current -> /opt/harness-agent/releases/v0.1.0   # Symlink trỏ bản đang chạy
├── releases/
│   ├── v0.1.0/
│   │   └── bin/
│   │       ├── 9router-go          # fork-persional/9router-go (GOAMD64=v1)
│   │       ├── picoclaw            # fork-persional/picoclaw (GOAMD64=v1)
│   │       ├── webhook-bridge      # PR Webhook Receiver + SQLite dedup
│   │       ├── mcp-jira            # MCP Server (mặc định tắt)
│   │       ├── mcp-lark            # MCP Server (mặc định tắt)
│   │       └── mcp-git-sys         # MCP Server (mặc định tắt)
│   └── v0.1.1/ ...
├── config/                         # chmod 700 (chứa cấu hình & secrets)
│   ├── 9router.env                 # JWT_SECRET, INITIAL_PASSWORD, PORT=20128 (chmod 600)
│   ├── harness.env                 # Secrets cho webhook-bridge (chmod 600)
│   └── picoclaw-config.json        # Cấu hình Discord, 9Router & bật/tắt từng MCP (chmod 600)
├── data/                           # ReadWritePaths cho tất cả systemd units
│   ├── 9router/                    # DATA_DIR của 9router-go
│   ├── picoclaw-workspace/         # AGENTS.md, HEARTBEAT.md
│   ├── webhook-bridge.db           # File SQLite WAL của webhook-bridge
│   └── backups/                    # Lưu 7 bản backup gần nhất
└── logs/                           # Log phụ (log chính xem qua journalctl)
```

**Lưu ý phân quyền:** Chạy dưới user `stephen` (thuộc nhóm `docker` và có quyền đọc `/home/stephen/*.log`) giúp `mcp-git-sys` khi được bật có thể đọc được trực tiếp:
* `/home/stephen/quick-tunnel.log`
* `/home/stephen/memostack/quick-tunnel.log`
* `/home/stephen/nodepilot/quick-tunnel.log`
* Và gọi `docker ps` / `systemctl is-active` mà không cần cấp `sudo` cho tiến trình Agent.

---

## 3. Cấu hình 3 `systemd` Services (Chạy lẻ, chung `/opt/harness-agent/`)

Các file mẫu được quản lý trong `deploy/systemd/`:
1. **`/etc/systemd/system/9router.service` (Bật mặc định):** Chạy `/opt/harness-agent/current/bin/9router-go serve`, nạp `/opt/harness-agent/config/9router.env`, `DATA_DIR=/opt/harness-agent/data/9router`, `PORT=20128`, `GOMEMLIMIT=60MiB`, `MemoryHigh=70M`, `MemoryMax=100M`, `ReadWritePaths=/opt/harness-agent/data`.
2. **`/etc/systemd/system/picoclaw.service` (Bật mặc định):** Chạy `/opt/harness-agent/current/bin/picoclaw gateway`, dùng `PICOCLAW_CONFIG=/opt/harness-agent/config/picoclaw-config.json`, `GOMEMLIMIT=40MiB`, `MemoryHigh=65M`, `MemoryMax=90M`, `ReadWritePaths=/opt/harness-agent/data`.
3. **`/etc/systemd/system/webhook-bridge.service` (TẮT mặc định — bật bằng `fxz enable webhook`):** Chạy `/opt/harness-agent/current/bin/webhook-bridge -listen 127.0.0.1:8090 -db /opt/harness-agent/data/webhook-bridge.db`, nạp `/opt/harness-agent/config/harness.env`, `GOMEMLIMIT=20MiB`, `MemoryHigh=25M`, `MemoryMax=40M`, `ReadWritePaths=/opt/harness-agent/data`.

**Lệnh kích hoạt phần lõi lần đầu trên `homeserver310306`:**
```bash
sudo systemctl daemon-reload
sudo systemctl enable --now 9router.service picoclaw.service
# webhook-bridge.service giữ disabled mặc định; chỉ bật khi chạy: fxz enable webhook
systemctl status 9router picoclaw --no-pager
```

---

## 4. Chiến lược Cloudflare Tunnel cho Webhook công khai

Đặc điểm rất quan trọng đã ghi nhận trong `huong_dan_khoi_dong_va_tra_cuu_tunnel.txt`:
* **Quick Tunnel (`*.trycloudflare.com`) bị đổi subdomain mỗi lần reboot hoặc restart service.**
* Đối với **GitHub/GitLab Webhook**, nếu URL bị đổi mà không cập nhật lại Webhook setting trên GitHub/GitLab, mọi sự kiện PR sẽ bị mất cho đến khi cập nhật tay.

Vì vậy có **2 phương án** triển khai rõ ràng:

### Phương án A (Khuyến nghị cho Production): Cloudflare Named Tunnel với Tên miền riêng
Nếu bạn có 1 domain trỏ DNS về Cloudflare (Free Plan):
1. Tạo 1 Named Tunnel (ví dụ `homeserver-agent`) qua Cloudflare Zero Trust hoặc `cloudflared tunnel create`.
2. Cấu hình ingress `/etc/cloudflared/config.yml`:
   ```yaml
   tunnel: <TUNNEL-UUID>
   credentials-file: /etc/cloudflared/<TUNNEL-UUID>.json

   ingress:
     - hostname: agent-hook.yourdomain.com
       service: http://127.0.0.1:8090
     # Bảo mật: CHẶN mọi đường dẫn khác ngoài /webhooks/* nếu muốn!
     # Hoặc dùng path regex để không bao giờ lộ /metrics ra Internet:
     - hostname: agent-hook.yourdomain.com
       path: ^/webhooks/(github|gitlab)$
       service: http://127.0.0.1:8090
     - service: http_status:404
   ```
3. **Lợi ích kép:**
   * URL `https://agent-hook.yourdomain.com/webhooks/github` **cố định vĩnh viễn** qua mọi lần tắt/bật máy.
   * Khóa đường dẫn `/healthz` và `/metrics` chỉ cho phép truy cập nội bộ (`127.0.0.1` hoặc Tailscale), chặn hoàn toàn từ Internet (`404`).

### Phương án B (Nếu chưa có tên miền): Quick Tunnel + Tự động đồng bộ URL
Theo đúng mô hình 3 service hiện tại (`tunnel-wavelink`, `tunnel-memostack`, `tunnel-nodepilot`):
1. Tạo `/etc/systemd/system/tunnel-harness-agent.service` lắng nghe `http://127.0.0.1:8090`, ghi log vào `/home/stephen/harness-agent-tunnel.log` (cùng mẫu 3 service hiện có).
2. Bổ sung vào `~/get-tunnels.sh` dòng thứ 4 cho `Harness Agent (Port 8090)`.
3. **Cơ chế chống mất Webhook khi đổi URL:**
   * Ngay khi `harness-agent` khởi động (hoặc `vitals_watchdog` phát hiện URL trong `/home/stephen/harness-agent-tunnel.log` thay đổi so với giá trị lưu trong bảng `kv_state` của SQLite):
     1. Tự động gửi thông báo lên Discord: `"⚠️ URL Webhook Harness Agent vừa đổi sang: https://<new>.trycloudflare.com/webhooks/github"`.
     2. *(Tùy chọn nâng cao)* Gọi GitHub REST API (`PATCH /repos/{owner}/{repo}/hooks/{hook_id}`) bằng `GITHUB_TOKEN` để tự động cập nhật lại URL Webhook trên các repo đang theo dõi mà không cần thao tác tay!

---

## 5. Bảo vệ endpoint nội bộ & Kiểm tra sau cài đặt

1. **Không mở thêm cổng trên UFW/Router:** `127.0.0.1:8090` chỉ chấp nhận kết nối loopback. Khi bạn đứng trên máy Windows (`100.80.113.123`) muốn xem `/metrics`, dùng SSH tunnel hoặc trực tiếp qua SSH:
   ```powershell
   ssh homeserver "curl -s http://127.0.0.1:8090/healthz"
   ```
2. **Kiểm tra tác động RAM tổng thể sau khi bật `harness-agent`:**
   ```bash
   free -h
   ps -eo pid,ppid,rss,comm --sort=-rss | grep -E 'harness|mcp-'
   systemd-cgtop -n 1 /system.slice/harness-agent.service
   ```
   Mục tiêu xác nhận: Tổng `rss` của `harness-agent` + `mcp-jira` + `mcp-lark` + `mcp-git-sys` nằm dưới `100 MiB` (`102400 KiB`) và Swap sử dụng không tăng bất thường.
