# 08. Triển khai trên Homeserver (`homeserver310306`), Systemd & Cloudflare Tunnel

Tài liệu này hướng dẫn cấu hình hạ tầng thực tế trên máy chủ **Acer Aspire 5733Z (`homeserver310306`)** chạy **Ubuntu 24.04.5 LTS** để vận hành `harness-agent` 24/7 không xung đột với các dự án đang chạy (WaveLink, MemoStack, NodePilot).

---

## 1. Ma trận phân bổ cổng cập nhật (Port Allocation Matrix)

Dựa trên bảng cổng hiện tại trong `thong_tin_home_server.txt` và `huong_dan_khoi_dong_va_tra_cuu_tunnel.txt`, `harness-agent` sử dụng cổng **`127.0.0.1:8090`** (tách biệt hoàn toàn với 8080, 8088, 17880):

| Cổng (Port) | Giao thức | Bind Address | Dịch vụ / Tiến trình | Ghi chú |
| :--- | :--- | :--- | :--- | :--- |
| `22` | TCP | `0.0.0.0` (chặn qua Tailscale/SSH Key) | OpenSSH Server | Quản trị SSH từ `100.80.113.123` (`ssh homeserver`) |
| `80` | TCP | `0.0.0.0` | Nginx System (Host) | Trang mặc định Ubuntu |
| `3306`, `33060` | TCP | `127.0.0.1` / host | MySQL Server (Native) | DB cho WaveLink (`audio_app`) |
| `8080` | TCP | Host | `wavelink-backend` (Docker) | Có `tunnel-wavelink.service` |
| `8088` | TCP | `127.0.0.1` | `memostack-nginx` (Docker) -> `:5000` | Có `tunnel-memostack.service` |
| `17880` | TCP | `127.0.0.1` | `hscc-api.service` (Native NodePilot) | Có `tunnel-nodepilot.service` |
| **`8090`** *(MỚI)* | **TCP** | **`127.0.0.1`** | **`harness-agent.service` (Native Go)** | **Webhook Receiver (`/webhooks/*`) + `/healthz` + `/metrics`** |
| `41641` | UDP | `0.0.0.0` | Tailscale Daemon (`tailscale0`) | IP cố định `100.123.94.61` |

---

## 2. Cấu trúc thư mục triển khai trên Server (`homeserver310306`)

Thay vì chạy lẫn vào `/home/stephen` hoặc dùng Docker, `harness-agent` được bố trí chuẩn FHS Linux với cơ chế **atomic symlink** phục vụ rollback tức thì:

```text
/opt/harness-agent/
├── current -> /opt/harness-agent/releases/v0.1.0   # Symlink trỏ bản đang chạy
└── releases/
    ├── v0.1.0/
    │   └── bin/
    │       ├── harness-agent
    │       ├── mcp-jira
    │       ├── mcp-lark
    │       └── mcp-git-sys
    └── v0.1.1/ ...

/etc/harness-agent/
├── config.yaml          # Cấu hình production (chmod 644)
└── secrets.env          # Biến môi trường nhạy cảm (chmod 600, sở hữu stephen:stephen)

/var/lib/harness-agent/
├── agent.db             # File SQLite chính (kèm .db-wal, .db-shm)
└── backups/             # Lưu 7 bản backup SQLite gần nhất
```

**Lưu ý phân quyền:** Chạy dưới user `stephen` (hoặc user riêng trong nhóm `docker` và có quyền đọc `/home/stephen/*.log`) giúp `mcp-git-sys` đọc được trực tiếp:
* `/home/stephen/quick-tunnel.log`
* `/home/stephen/memostack/quick-tunnel.log`
* `/home/stephen/nodepilot/quick-tunnel.log`
* Và gọi `docker ps` / `systemctl is-active` mà không cần cấp `sudo` cho tiến trình Agent.

---

## 3. Cấu hình `systemd` Service (`harness-agent.service`)

File: `/etc/systemd/system/harness-agent.service`

```ini
[Unit]
Description=Personal AI Harness Agent & MCP Orchestrator
Documentation=https://github.com/tranducanh3103/harness-agent
After=network-online.target tailscaled.service
Wants=network-online.target

[Service]
Type=simple
User=stephen
Group=stephen
WorkingDirectory=/var/lib/harness-agent

# Biến môi trường & Tối ưu Go GC cho RAM thấp
EnvironmentFile=/etc/harness-agent/secrets.env
Environment="TZ=Asia/Ho_Chi_Minh"
Environment="GOMEMLIMIT=65MiB"
Environment="GOGC=50"

ExecStart=/opt/harness-agent/current/bin/harness-agent -config /etc/harness-agent/config.yaml

# Tự phục hồi khi crash hoặc reboot
Restart=always
RestartSec=5s
StartLimitIntervalSec=300
StartLimitBurst=5
TimeoutStopSec=15s

# Giới hạn tài nguyên cgroup bảo vệ WaveLink / MemoStack / MySQL
MemoryHigh=95M
MemoryMax=128M
CPUQuota=80%
TasksMax=64

# Hardening nhẹ (giữ nguyên khả năng đọc /proc và chạy docker ps / systemctl status)
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/harness-agent

StandardOutput=journal
StandardError=journal
SyslogIdentifier=harness-agent

[Install]
WantedBy=multi-user.target
```

**Lệnh kích hoạt lần đầu trên `homeserver310306`:**
```bash
sudo systemctl daemon-reload
sudo systemctl enable --now harness-agent.service
sudo systemctl status harness-agent.service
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
