# 02. Cấu trúc thư mục Monorepo & Quy ước kỹ thuật

Tài liệu này định nghĩa cấu trúc thư mục mã nguồn cho dự án `harness-agent`, ranh giới giữa các package và các quy ước code nhằm giữ dự án sạch sẽ, dễ kiểm thử và biên dịch ra 4 static binaries từ một module duy nhất.

---

## 1. Chiến lược Monorepo: Single `go.mod`, Multi-Binary

Dự án sử dụng **1 `go.mod` duy nhất ở thư mục gốc** (`module github.com/tranducanh3103/harness-agent`) thay vì tách 4 repo hoặc `go.work` phức tạp.

**Lợi ích:**
* Dùng chung trực tiếp các package nội bộ (`internal/pkg/httputil`, `internal/pkg/sanitize`, `internal/mcpproto`) giữa `harness-agent` và 3 MCP server mà không cần publish version trung gian.
* Một lệnh CI duy nhất kiểm thử, lint và build ra 4 file thực thi độc lập:
  1. `bin/harness-agent` (Orchestrator chính)
  2. `bin/mcp-jira` (MCP Server cho Jira)
  3. `bin/mcp-lark` (MCP Server cho Lark)
  4. `bin/mcp-git-sys` (MCP Server cho Git PR Diff & Homeserver Vitals)

---

## 2. Sơ đồ cây thư mục chi tiết

```text
F:\Build\Harness-agent\
├── Architecture Specification.md          # Đặc tả kiến trúc tổng quan gốc
├── README.md                              # Trang chủ tài liệu & chỉ mục điều hướng
├── go.mod                                 # Module definition (Go 1.24+)
├── go.sum
├── Taskfile.yml                           # (Hoặc Makefile) Tự động hóa build/test/deploy đa nền tảng
├── .golangci.yml                          # Cấu hình linter chuẩn
├── .gitignore
├── .env.example                           # Mẫu biến môi trường cho Dev local
│
├── .github/
│   └── workflows/
│       ├── ci.yml                         # Lint, Test -race, Govulncheck, Build check GOAMD64=v1
│       └── release-deploy.yml             # Build static binaries, GitHub Release & Deploy Homeserver
│
├── .vscode/
│   ├── settings.json                      # Cấu hình gopls, format on save, build tags
│   └── launch.json                        # Cấu hình debug từng binary (agent / mcp-jira / ...)
│
├── cmd/                                   # Entrypoints (mỏng, chỉ parse flags/config & gọi Run())
│   ├── agent/
│   │   └── main.go                        # Binary: harness-agent
│   ├── mcp-jira/
│   │   └── main.go                        # Binary: mcp-jira
│   ├── mcp-lark/
│   │   └── main.go                        # Binary: mcp-lark
│   └── mcp-git-sys/
│       └── main.go                        # Binary: mcp-git-sys
│
├── internal/                              # Mã nguồn nội bộ, không export ra ngoài repo
│   ├── app/                               # Bootstrap & Lifecycle wiring cho harness-agent
│   │   ├── app.go                         # Khởi tạo Store, MCP Manager, LLM, Discord, Cron, HTTP, Signal handling
│   │   └── health.go                      # Tổng hợp trạng thái sống của toàn hệ thống (/healthz, /metrics)
│   │
│   ├── config/                            # Đọc config.yaml + env overrides + validation khi khởi động
│   │   ├── config.go
│   │   └── validate.go
│   │
│   ├── agent/                             # Bộ não điều phối trung tâm (ReAct Loop)
│   │   ├── orchestrator.go                # Điều phối luồng suy luận, tool calling, giới hạn vòng lặp
│   │   ├── prompt.go                      # System prompt templates & prompt-injection delimiters
│   │   ├── context_builder.go             # Ghép short-term memory từ SQLite + system state
│   │   └── workflows.go                   # Các kịch bản cố định: Morning Briefing, PR Review Summary
│   │
│   ├── llm/                               # Client giao tiếp với 9Router (OpenAI-Compatible API)
│   │   ├── client.go                      # Interface LLMProvider + HTTP client (timeout, retry, backoff)
│   │   ├── types.go                       # ChatCompletionRequest/Response, ToolCall structs
│   │   └── circuit_breaker.go             # Ngắt mạch tạm thời nếu 9Router mất kết nối liên tục
│   │
│   ├── mcpclient/                         # Quản lý vòng đời & giao tiếp JSON-RPC 2.0 với MCP Servers
│   │   ├── manager.go                     # Registry các MCP server, healthcheck, auto-restart & shutdown
│   │   ├── process.go                     # Quản lý os/exec stdio pipe, bắt stderr log, timeout từng tool call
│   │   └── router.go                      # Ánh xạ tool_name -> đúng MCP server đích
│   │
│   ├── store/                             # Lớp lưu trữ SQLite (Pure Go modernc.org/sqlite)
│   │   ├── sqlite.go                      # Mở DB, áp dụng PRAGMA tối ưu RAM, runner migration
│   │   ├── memory_repo.go                 # Lưu & truy vấn lịch sử hội thoại theo channel/thread
│   │   ├── dedup_repo.go                  # Chống trùng lặp sự kiện Webhook (Delivery ID / PR SHA)
│   │   ├── outbox_repo.go                 # Hàng đợi gửi lại thông báo Discord nếu gặp lỗi mạng tạm thời
│   │   └── schedule_repo.go               # Lịch sử chạy Cron & kv_state
│   │
│   ├── channel/
│   │   └── discord/                       # Tích hợp Discord Bot
│   │       ├── bot.go                     # Gateway WebSocket, Slash command registration, graceful close
│   │       ├── handlers.go                # Xử lý /ask, /briefing, /jira, /schedule, /server, /tunnels
│   │       ├── auth.go                    # Kiểm tra Allowlist Discord User ID (RBAC)
│   │       └── formatter.go               # Render Markdown/Embeds & cắt tin nhắn an toàn <= 2000 ký tự
│   │
│   ├── webhook/                           # HTTP Receiver nhận sự kiện từ GitHub / GitLab
│   │   ├── server.go                      # net/http server lắng nghe 127.0.0.1:8090
│   │   ├── verify.go                      # Xác thực X-Hub-Signature-256 (GitHub) & X-Gitlab-Token
│   │   ├── parser.go                      # Bóc tách PR event gọn nhẹ trước khi đẩy vào worker queue
│   │   └── queue.go                       # Bounded worker pool xử lý bất đồng bộ (trả 202 Accepted ngay)
│   │
│   ├── scheduler/                         # Bộ lập lịch Cron (robfig/cron/v3)
│   │   └── cron.go                        # Đăng ký jobs theo TZ Asia/Ho_Chi_Minh, anti-overlap lock
│   │
│   ├── mcpservers/                        # Logic nghiệp vụ của 3 MCP Servers (tách sạch để dễ test)
│   │   ├── jira/
│   │   │   ├── server.go                  # Đăng ký MCP tools cho Jira
│   │   │   ├── client.go                  # Jira REST API v3 client
│   │   │   └── filter.go                  # Pre-filtering JSON + chuyển Atlassian ADF -> text gọn
│   │   ├── lark/
│   │   │   ├── server.go                  # Đăng ký MCP tools cho Lark
│   │   │   ├── auth.go                    # Tự động cấp & làm mới tenant_access_token
│   │   │   ├── client.go                  # Lark Open API (Calendar / Bitable / Task)
│   │   │   └── filter.go                  # Pre-filtering lịch & task
│   │   └── gitsys/
│   │       ├── server.go                  # Đăng ký MCP tools cho Git & System Vitals
│   │       ├── git_client.go              # GitHub / GitLab REST API lấy PR diff & metadata
│   │       ├── diff_filter.go             # Loại bỏ lockfiles/binary, cắt bớt diff vượt ngưỡng token
│   │       ├── sys_vitals.go              # Đọc CPU, RAM/Swap, Disk, systemd services, Docker containers
│   │       └── tunnels.go                 # Đọc URL hiện tại từ các file quick-tunnel.log trên server
│   │
│   └── pkg/                               # Tiện ích dùng chung nội bộ trong repo
│       ├── httputil/                      # Shared HTTP client với timeout, user-agent & retry
│       ├── textutil/                      # Truncate UTF-8 an toàn, strip control chars
│       └── version/                       # Biến BuildVersion, GitCommit, BuildDate inject qua -ldflags
│
├── migrations/                            # SQL migration files (embed vào binary bằng //go:embed)
│   └── 001_init.sql
│
├── configs/
│   ├── config.dev.example.yaml            # Cấu hình mẫu môi trường dev local Windows
│   └── config.prod.example.yaml           # Cấu hình mẫu môi trường homeserver310306
│
├── deploy/                                # Tài nguyên triển khai lên Ubuntu 24.04.5 LTS
│   ├── systemd/
│   │   ├── harness-agent.service          # Unit chính cho Agent
│   │   └── tunnel-harness-agent.service   # Unit Quick Tunnel (nếu chưa dùng Named Tunnel)
│   ├── cloudflared/
│   │   └── config.named-tunnel.example.yml
│   └── scripts/
│       ├── install-homeserver.sh          # Thiết lập thư mục /opt, /etc, /var/lib lần đầu
│       ├── redeploy-harness.sh            # Script pull & atomic swap tương tự redeploy-wavelink.sh
│       └── check-health.sh                # Kiểm tra nhanh RSS RAM, systemd status & /healthz
│
├── testdata/                              # Dữ liệu mẫu (Golden JSON) phục vụ test không cần mạng
│   ├── jira/
│   ├── lark/
│   ├── git/
│   └── webhooks/
│
└── docs/                                  # Bộ tài liệu kỹ thuật chi tiết (01..10)
```

---

## 3. Đồ thị phụ thuộc (Dependency Rules)

Để tránh vòng lặp phụ thuộc (import cycle) và giữ kiến trúc sạch:

```text
cmd/agent           ---> internal/app
internal/app        ---> config, agent, llm, mcpclient, store, channel/discord, webhook, scheduler
internal/agent      ---> llm, mcpclient, store
internal/channel/*  ---> agent, store
internal/webhook    ---> agent, store
internal/scheduler  ---> agent, store

cmd/mcp-jira        ---> internal/mcpservers/jira    ---> internal/pkg/*
cmd/mcp-lark        ---> internal/mcpservers/lark    ---> internal/pkg/*
cmd/mcp-git-sys     ---> internal/mcpservers/gitsys  ---> internal/pkg/*
```

**Quy tắc cấm:**
1. `internal/mcpservers/*` **không được phép** import `internal/store`, `internal/agent`, `internal/llm` hay `internal/channel`. Các MCP Server phải hoàn toàn độc lập (stateless theo từng tool call), giao tiếp với thế giới bên ngoài chỉ qua `stdin`/`stdout` (JSON-RPC 2.0) và HTTP API đích.
2. `internal/agent` **không được phép** import `discordgo` hay `net/http` webhook handler. Agent chỉ nhận đầu vào chuẩn hóa (`AgentRequest`) và trả về `AgentResponse`.

---

## 4. Quy ước viết code & Linting (`.golangci.yml`)

### Quy tắc cốt lõi
1. **Context đầu tiên:** Mọi hàm I/O (HTTP, SQLite, MCP call, Exec) phải nhận `ctx context.Context` làm tham số đầu tiên và tôn trọng `ctx.Done()`.
2. **Không bao giờ nuốt lỗi (`err`):** Mọi lỗi phải được wrap ngữ cảnh bằng `fmt.Errorf("jira search jql: %w", err)`. Trong MCP server, lỗi nghiệp vụ (ví dụ JQL sai cú pháp) trả về dưới dạng MCP Tool Error (`IsError: true`) để LLM tự hiểu và sửa lại, còn lỗi hệ thống nghiêm trọng mới log ra `stderr`.
3. **Không dùng `fmt.Println` trong MCP Server:** Trong tiến trình MCP dùng `stdio`, `os.Stdout` **dành riêng 100% cho khung dữ liệu JSON-RPC 2.0**. Bất kỳ log nào in nhầm ra `stdout` sẽ làm hỏng giao thức! Mọi `slog` trong MCP server bắt buộc ghi ra `os.Stderr` (để `harness-agent` hứng và chuyển tiếp vào `journald`).
4. **Giới hạn kích thước đọc Body:** Mọi `io.ReadAll` đọc HTTP response từ Jira/Lark/GitHub hoặc Webhook đều phải bọc qua `io.LimitReader(resp.Body, maxBytes)` (ví dụ `2 MiB` cho API, `1 MiB` cho Webhook) để chống bùng nổ RAM.
5. **Graceful Shutdown chuẩn:** Bắt `syscall.SIGINT`, `syscall.SIGTERM`. Trình tự tắt bắt buộc:
   1. Ngừng nhận Webhook mới (`httpServer.Shutdown(5s)`).
   2. Dừng Cron scheduler (`cron.Stop()` và đợi job đang chạy xong).
   3. Đóng Discord Gateway WebSocket (`session.Close()`).
   4. Đóng các pipe `stdin` tới 3 MCP Server con và đợi tiến trình con thoát sạch (timeout 3s trước khi `SIGKILL`).
   5. Đóng kết nối SQLite (`db.Close()`).

### Bộ Linter đề xuất (`.golangci.yml`)
Bật tối thiểu các linter sau trong CI và IDE:
* `govet`, `errcheck`, `staticcheck`, `unused`, `ineffassign`
* `bodyclose` (bắt buộc đóng `resp.Body` để tránh rò rỉ file descriptor/RAM)
* `noctx` (bắt buộc truyền `context.Context` khi tạo HTTP request)
* `exhaustive` (kiểm tra đủ case trong `switch` enum)
* `gofmt` / `goimports`
