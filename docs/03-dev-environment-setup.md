# 03. Môi trường Phát triển (Dev Local Windows 11 & Staging Homeserver)

Tài liệu này hướng dẫn thiết lập đầy đủ môi trường lập trình trên máy cá nhân Windows 11 (`Stephen-Gamminglap`, IP Tailscale `100.80.113.123`), quy trình kiểm thử độc lập các MCP Server, giả lập Webhook và đồng bộ thử nghiệm lên `homeserver310306` (`100.123.94.61`).

---

## 1. Công cụ cần cài đặt trên máy Dev (Windows 11)

| Công cụ | Mục đích | Lệnh cài đặt nhanh (`winget` / `go install`) |
| :--- | :--- | :--- |
| **Go Toolchain (1.24+)** | Biên dịch, test, cross-compile `linux/amd64` | `winget install GoLang.Go` |
| **Git & GitHub CLI** | Quản lý source, tạo release, cập nhật secrets | `winget install Git.Git GitHub.cli` |
| **Task (go-task)** | Chạy script build/test/deploy chuẩn hóa thay Make trên Windows | `winget install Task.Task` |
| **golangci-lint** | Kiểm tra chất lượng code & phát hiện leak (`bodyclose`, `noctx`) | `go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest` |
| **govulncheck** | Quét lỗ hổng bảo mật trong dependencies | `go install golang.org/x/vuln/cmd/govulncheck@latest` |
| **SQLite CLI (`sqlite3`)** | Kiểm tra dữ liệu `agent.db` cục bộ khi debug | `winget install SQLite.SQLite` |
| **Cloudflared** | Mở quick tunnel tạm thời trên Windows để test GitHub Webhook thật | `winget install Cloudflare.cloudflared` |
| **Node.js (LTS)** | Chạy **MCP Inspector** (`@modelcontextprotocol/inspector`) để test từng MCP server trực quan | `winget install OpenJS.NodeJS.LTS` |
| **OpenSSH & Tailscale** | Đã có sẵn kết nối `ssh homeserver` (`100.123.94.61`) | Kiểm tra bằng `ssh homeserver "uname -a"` |

---

## 2. Phân tách 3 môi trường vận hành (Profiles)

Hệ thống tách biệt rạch ròi 3 profile để tránh việc code thử nghiệm trên Windows làm nhiễu kênh Discord thật hoặc sửa nhầm dữ liệu Jira/Lark production.

| Thuộc tính | `dev` (Windows 11 Local) | `staging` (Homeserver Dry-Run) | `prod` (Homeserver 24/7) |
| :--- | :--- | :--- | :--- |
| **OS chạy** | Windows 11 (`GOOS=windows`) | Ubuntu 24.04.5 LTS (`GOAMD64=v1`) | Ubuntu 24.04.5 LTS (`GOAMD64=v1`) |
| **Discord Bot** | App/Bot riêng (`Harness-Dev`), server Discord test riêng | Bot riêng hoặc kênh `#bot-staging` riêng | Bot `Harness-Prod`, kênh cá nhân chính |
| **SQLite Path** | `./tmp/dev-agent.db` | `/var/lib/harness-agent-staging/agent.db` | `/var/lib/harness-agent/agent.db` |
| **Webhook Port** | `127.0.0.1:18090` | `127.0.0.1:18091` (chỉ test nội bộ qua Tailscale) | `127.0.0.1:8090` (qua Cloudflare Tunnel) |
| **Cron Scheduler** | Tắt mặc định (`cron.enabled: false`), chỉ trigger tay qua HTTP/CLI | Bật với lịch test hoặc dry-run | Bật đầy đủ (`Asia/Ho_Chi_Minh`) |
| **MCP `mcp-git-sys`** | Mock system vitals khi chạy trên Windows (`runtime.GOOS == "windows"`) | Đọc `/proc` & `systemctl` thật ở chế độ read-only | Đọc `/proc`, `systemctl`, `docker ps`, tunnel logs |
| **Write Tools** | Bắt buộc `dry_run: true` (chỉ log, không comment lên Jira thật) | `dry_run: true` hoặc chỉ test trên project sandbox | Yêu cầu xác nhận qua Discord button/reply |

> [!IMPORTANT]
> Khi chạy `mcp-git-sys` trên Windows để dev, các hàm đọc Linux `/proc/meminfo`, `systemctl status` và `/home/stephen/*.log` sẽ không tồn tại. Do đó `internal/mcpservers/gitsys/sys_vitals.go` cần tách build tags (`sys_vitals_linux.go` và `sys_vitals_windows.go` trả về dữ liệu giả lập hợp lệ).

---

## 3. Cấu trúc file cấu hình (`config.yaml` & `.env`)

Tách bạch **cấu hình phi bí mật** (`config.yaml` — có thể version template trong `configs/`) và **thông tin nhạy cảm** (`.env` / `secrets.env` — không bao giờ commit lên Git).

### 3.1. Mẫu `.env.example` (Dùng cho Dev Local & Production `secrets.env`)

```dotenv
# === Môi trường ===
APP_ENV=dev
TZ=Asia/Ho_Chi_Minh

# === 9Router (OpenAI-Compatible LLM Gateway) ===
LLM_BASE_URL=https://your-9router-endpoint.example/v1
LLM_API_KEY=sk-9router-xxxxxxxx
LLM_MODEL_FAST=gpt-4o-mini
LLM_MODEL_SMART=claude-3-7-sonnet

# === Discord ===
DISCORD_BOT_TOKEN=MTxxxxxxxxxxxxxxxxxxxxxxxx
DISCORD_GUILD_ID=123456789012345678
DISCORD_NOTIFY_CHANNEL_ID=123456789012345678
DISCORD_OWNER_IDS=987654321098765432

# === Git Webhooks ===
GITHUB_WEBHOOK_SECRET=whsec_xxxxxxxxxxxxxxxx
GITLAB_WEBHOOK_TOKEN=glpat_xxxxxxxxxxxxxxxx
GITHUB_TOKEN=github_pat_xxxxxxxxxxxxxxxx
GITLAB_TOKEN=glpat_xxxxxxxxxxxxxxxx

# === Jira ===
JIRA_BASE_URL=https://your-domain.atlassian.net
JIRA_EMAIL=you@example.com
JIRA_API_TOKEN=ATATT3xxxxxxxxxxxxxxxx

# === Lark Open API ===
LARK_APP_ID=cli_xxxxxxxxxxxxxxxx
LARK_APP_SECRET=xxxxxxxxxxxxxxxxxxxxxxxx
LARK_USER_OPEN_ID=ou_xxxxxxxxxxxxxxxx
```

### 3.2. Mẫu `configs/config.dev.example.yaml`

```yaml
app:
  env: dev
  log_level: debug
  log_format: text # text cho dev dễ đọc; prod dùng json cho journald

http:
  listen_addr: "127.0.0.1:18090"
  max_body_bytes: 1048576 # 1 MiB
  read_timeout: 5s
  write_timeout: 10s

sqlite:
  path: "./tmp/dev-agent.db"
  busy_timeout_ms: 5000
  cache_size_kb: 4096
  retention_days: 14

agent:
  max_iterations: 6
  tool_timeout: 15s
  llm_timeout: 45s
  max_history_messages: 10
  max_concurrent_jobs: 2
  dry_run_mutations: true # Không cho phép ghi/comment thật lên Jira khi đang dev

cron:
  enabled: false
  timezone: "Asia/Ho_Chi_Minh"
  morning_briefing_expr: "0 8 * * 1-5"  # 08:00 Thứ 2 - Thứ 6
  evening_wrapup_expr: "30 18 * * 1-5"  # 18:30 Thứ 2 - Thứ 6
  vitals_watchdog_expr: "*/15 * * * *"  # Mỗi 15 phút kiểm tra RAM/Tunnel

mcp:
  startup_timeout: 5s
  restart_backoff_initial: 1s
  restart_backoff_max: 30s
  servers:
    - name: jira
      binary: "./bin/mcp-jira.exe" # Prod: /opt/harness-agent/current/bin/mcp-jira
      enabled: true
    - name: lark
      binary: "./bin/mcp-lark.exe"
      enabled: true
    - name: git-sys
      binary: "./bin/mcp-git-sys.exe"
      enabled: true

gitsys:
  tunnel_logs:
    wavelink: "/home/stephen/quick-tunnel.log"
    memostack: "/home/stephen/memostack/quick-tunnel.log"
    nodepilot: "/home/stephen/nodepilot/quick-tunnel.log"
  watched_systemd_units:
    - "tunnel-wavelink.service"
    - "tunnel-memostack.service"
    - "tunnel-nodepilot.service"
    - "hscc-api.service"
    - "mysql.service"
  watched_docker_containers:
    - "wavelink-backend"
    - "memostack-api"
    - "memostack-db"
    - "memostack-nginx"
```

---

## 4. Tự động hóa tác vụ Dev với `Taskfile.yml`

Sử dụng `Taskfile.yml` giúp các lệnh chạy nhất quán trên cả Windows PowerShell và Ubuntu bash/GitHub Actions:

```yaml
version: '3'

vars:
  BIN_DIR: bin
  LDFLAGS: -s -w

tasks:
  build:local:
    desc: Build toàn bộ 4 binaries cho Windows dev local
    cmds:
      - go build -o {{.BIN_DIR}}/harness-agent.exe ./cmd/agent
      - go build -o {{.BIN_DIR}}/mcp-jira.exe ./cmd/mcp-jira
      - go build -o {{.BIN_DIR}}/mcp-lark.exe ./cmd/mcp-lark
      - go build -o {{.BIN_DIR}}/mcp-git-sys.exe ./cmd/mcp-git-sys

  build:linux-p6200:
    desc: Cross-compile static binaries cho Intel Pentium P6200 (GOAMD64=v1)
    env:
      GOOS: linux
      GOARCH: amd64
      GOAMD64: v1
      CGO_ENABLED: "0"
    cmds:
      - go build -trimpath -ldflags="{{.LDFLAGS}}" -o dist/linux-amd64/harness-agent ./cmd/agent
      - go build -trimpath -ldflags="{{.LDFLAGS}}" -o dist/linux-amd64/mcp-jira ./cmd/mcp-jira
      - go build -trimpath -ldflags="{{.LDFLAGS}}" -o dist/linux-amd64/mcp-lark ./cmd/mcp-lark
      - go build -trimpath -ldflags="{{.LDFLAGS}}" -o dist/linux-amd64/mcp-git-sys ./cmd/mcp-git-sys

  test:
    desc: Chạy toàn bộ unit tests với race detector
    cmds:
      - go test -race -count=1 ./...

  lint:
    desc: Chạy golangci-lint và go vet
    cmds:
      - go vet ./...
      - golangci-lint run ./...

  inspect:jira:
    desc: Mở MCP Inspector UI để test mcp-jira độc lập trên trình duyệt
    deps: [build:local]
    cmds:
      - npx @modelcontextprotocol/inspector ./bin/mcp-jira.exe
```

---

## 5. Quy trình Debug & Test cục bộ trên Windows

### 5.1. Kiểm thử độc lập từng MCP Server (không cần chạy Discord hay 9Router)
1. Chạy `task inspect:jira` (hoặc tương tự cho `mcp-lark`, `mcp-git-sys`).
2. Trình duyệt mở MCP Inspector tại `http://localhost:5173`.
3. Kiểm tra `tools/list`, điền tham số JSON mẫu cho `jira_get_my_issues` và xác minh JSON trả về đã được pre-filter gọn nhẹ (không còn custom fields rác).

### 5.2. Test GitHub Webhook thật từ Windows mà không cần deploy lên Server
1. Chạy `harness-agent.exe` ở local lắng nghe `127.0.0.1:18090`.
2. Mở terminal PowerShell khác và chạy:
   ```powershell
   cloudflared tunnel --url http://127.0.0.1:18090
   ```
3. Lấy URL `https://<random>.trycloudflare.com/webhooks/github` dán tạm vào một repo GitHub test cá nhân.
4. Hoặc dùng script replay webhook từ `testdata/webhooks/github_pr_opened.json` kèm chữ ký HMAC-SHA256 hợp lệ bắn thẳng vào `http://127.0.0.1:18090/webhooks/github`.

### 5.3. Cấu hình VS Code (`.vscode/settings.json` & `launch.json`)
* Thiết lập `"go.toolsManagement.autoUpdate": true`, `"editor.formatOnSave": true`, `"go.lintTool": "golangci-lint"`.
* Trong `launch.json`, tạo sẵn 4 cấu hình debug (`Launch Agent`, `Launch mcp-jira`, `Launch mcp-lark`, `Launch mcp-git-sys`) trỏ `envFile` tới `${workspaceFolder}/.env` để có thể đặt breakpoint trực tiếp trong ReAct Loop hoặc JSON-RPC handler.
* Cài extension **Remote - SSH** trên VS Code để khi cần có thể mở trực tiếp `/opt/harness-agent` hoặc `/etc/systemd/system` trên host `homeserver` (đã cấu hình sẵn trong `C:\Users\trand\.ssh\config`).
