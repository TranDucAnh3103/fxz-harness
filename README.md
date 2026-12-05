# FXZ harness — Personal AI Agent, VPS Brain & Notification Hub (`harness-agent`)

Trợ lý AI cá nhân, đầu não điều khiển VPS & hệ sinh thái dự án gọn nhẹ bằng Go (`v0.4.2`): hỗ trợ **53 Discord Slash Commands** phân quyền theo **4 nhóm / 10 kênh**, **PR Watcher chỉ thông báo (0 tốn token review)**, **Adaptive Daily Self-Learning**, **Vault AES-256-GCM + Root PIN 6 số**, **Tailscale Link Portal**, **YouTube -> WaveLink**, **MemoStack**, **NodePilot**, **9Router Quota Watcher**, Jira Cloud & Lark Base.

---

## Quickstart cùng AI Agent (Dành cho người dùng mới clone repo)

Bạn chỉ cần clone repository này về máy và bảo AI Coding Agent (**Antigravity, Claude Code, Codex, Cursor, Gemini CLI**) chạy câu lệnh:

> *"Hãy đọc [docs/12-agent-quickstart-and-fork-guide.md](./docs/12-agent-quickstart-and-fork-guide.md) và hướng dẫn/triển khai FXZ harness lên VPS và Discord riêng của tôi."*

> **[QUY TẮC FORK BẮT BUỘC KHI DÙNG LẠI]**
> Repository này liên kết với `picoclaw` và `9router-go`. Khi thiết lập cho người dùng mới, AI Agent **PHẢI hỏi bạn muốn fork `sipeed/picoclaw` và `luqman-v1/9router-go` vào tài khoản hoặc Organization GitHub nào của chính bạn** (qua `gh repo fork`), **tuyệt đối không dùng chung `fork-persional/*` hay Guild/Server ID cá nhân của tác giả**.

---

## Tổng quan nhanh & Hệ sinh thái Fork liên kết

```text
<WORKSPACE_ROOT>/
├── fxz-harness/   # 6 Go binaries + deploy + scripts (TranDucAnh3103/fxz-harness hoặc fork riêng)
├── picoclaw/      # Fork RIÊNG từ upstream sipeed/picoclaw (+ FXZ Discord slash/modal/policy patch)
└── 9router-go/    # Fork RIÊNG từ upstream luqman-v1/9router-go (Go LLM API Router cổng 20128)
```

| Thành phần | Repository gốc / Upstream | Vai trò |
| :--- | :--- | :--- |
| **Main Harness & MCP** | [TranDucAnh3103/fxz-harness](https://github.com/TranDucAnh3103/fxz-harness) | `webhook-bridge`, `mcp-jira`, `mcp-lark`, `mcp-git-sys`, `mcp-state`, `mcp-ecosystem`, `scripts/`, `deploy/`, docs |
| **Agent + Discord Bot** | Fork từ `sipeed/picoclaw` *(tài liệu tham chiếu: `fork-persional/picoclaw`)* | Lõi Go ReAct Loop, Discord Gateway, 53 slash commands, popup modals, Cron, MCP Client (`../picoclaw`) |
| **LLM API Router (Go)** | Fork từ `luqman-v1/9router-go` *(tài liệu tham chiếu: `fork-persional/9router-go`)* | Go proxy gateway (~42 MB RAM, `GOAMD64=v1`, xoay vòng API key & quota tracker, `../9router-go`, cổng `20128`) |

* **Đặc tả kiến trúc gốc:** [Architecture Specification.md](./docs/Architecture%20Specification.md)
* **Ngôn ngữ & Mô hình đóng gói:** Go (Golang) — 6 static binaries (`webhook-bridge`, `mcp-jira`, `mcp-lark`, `mcp-git-sys`, `mcp-state`, `mcp-ecosystem`) + `picoclaw` + `9router` (`CGO_ENABLED=0`, hỗ trợ `GOAMD64=v1` cho CPU đời cũ không AVX).
* **Bootstrap Discord 10 kênh tự động:** [scripts/setup-discord-channels.py](./scripts/setup-discord-channels.py) — tự tạo 4 category & 10 kênh cho Guild mới và sinh sẵn `discord-policy.json`.
* **Phân bổ cổng mặc định:** `webhook-bridge` (`127.0.0.1:8090`), Tailscale Link Portal (`<TAILSCALE_IP>:8091`), `picoclaw` (`127.0.0.1:18790`), `9router` (`127.0.0.1:20128`).

---

## Danh mục tài liệu kỹ thuật

| STT | Tài liệu | Nội dung chính |
| :--- | :--- | :--- |
| 00 | [Architecture Specification.md](./docs/Architecture%20Specification.md) | Đặc tả tổng quan kiến trúc, ràng buộc phần cứng và nguyên tắc thiết kế |
| 01 | [Công nghệ & Thư viện](./docs/01-tech-stack-and-dependencies.md) | Go toolchain (`GOAMD64=v1`), lựa chọn thư viện (Discord, SQLite Pure Go, MCP, Cron), phân bổ ngân sách RAM `< 100 MiB` |
| 02 | [Cấu trúc thư mục & Quy ước](./docs/02-project-structure-and-conventions.md) | Monorepo 1 `go.mod` / 4 binaries, sơ đồ package `cmd/` & `internal/`, coding conventions, `golangci-lint` |
| 03 | [Môi trường Dev Local & Staging](./docs/03-dev-environment-setup.md) | Cài đặt trên Windows 11 (`Stephen-Gamminglap`), VS Code, MCP Inspector, Tunnel test local, profile `dev`/`staging`/`prod`, schema `config.yaml` & `.env` |
| 04 | [Lõi Agent & ReAct Loop](./docs/04-agent-core-and-react-loop.md) | State machine ReAct, tích hợp 9Router (model routing, retry, circuit breaker), memory compaction, Cron & worker pool |
| 05 | [Đặc tả 3 MCP Servers](./docs/05-mcp-servers-specification.md) | Giao thức JSON-RPC 2.0 `stdio`, lifecycle tiến trình con, tool schemas & chiến lược pre-filtering cho `mcp-jira`, `mcp-lark`, `mcp-git-sys` |
| 06 | [Cơ sở dữ liệu SQLite](./docs/06-database-sqlite-schema.md) | PRAGMA tối ưu RAM/ổ cứng, DDL đầy đủ (memory, webhook dedup, cron audit, outbox), migration & backup |
| 07 | [Discord Bot & Webhook Interface](./docs/07-discord-and-webhook-interface.md) | Gateway intents tối thiểu, Slash Commands, RBAC theo Discord User ID, xác thực HMAC GitHub/GitLab & async queue |
| 08 | [Triển khai Homeserver & Mạng](./docs/08-homeserver-deployment-and-networking.md) | Ma trận cổng cập nhật, bố cục `/opt/harness-agent`, `systemd` unit & cgroup limits, Cloudflare Named Tunnel vs Quick Tunnel |
| 09 | [CI/CD, Testing & Rollback](./docs/09-cicd-and-release-pipeline.md) | GitHub Actions CI (`GOAMD64=v1`), CD qua Tailscale OAuth hoặc Pull-based script, Golden JSON tests & auto-rollback |
| 10 | [Bảo mật, Giám sát & Runbook](./docs/10-security-observability-and-runbook.md) | Chống Prompt Injection, quản lý secrets, `/healthz` & `/metrics`, xử lý sự cố (mất điện, đổi URL tunnel, OOM, 9Router lỗi) |
| 11 | [Kế hoạch CLI Tự động (`fxz.cmd`)](./docs/11-cli-automation-and-bootstrap-plan.md) | Bootstrap Wizard, bật/tắt & điền cấu hình tối đa 1–2 MCP cùng lúc, deploy hợp nhất vào `/opt/harness-agent/` |
| 12 | [Hướng dẫn Agent Quickstart & Fork RIÊNG](./docs/12-agent-quickstart-and-fork-guide.md) | Playbook từng bước để người khác clone `fxz-harness`, fork `picoclaw` + `9router-go` vào tài khoản riêng và deploy lên VPS |
| 13 | [Cài đặt VPS & Sổ tay Vận hành](./docs/13-vps-bootstrap-and-operations.md) | Kiểm tra CPU (`GOAMD64=v1`), `systemd` boot-first, bảo mật Tailscale Link Portal, backup/restore SQLite & rollback |
| S1 | [setup-discord-channels.py](./scripts/setup-discord-channels.py) | Script Python stdlib tự tạo 4 nhóm / 10 kênh Discord cho bất kỳ Guild ID nào & xuất `discord-policy.json` |

---

## Cấu hình AI Coding Agents (Claude, Gemini / Antigravity, Codex, Cursor)

Workspace đã được chuẩn bị sẵn hệ thống rule và skill đa tác nhân để mọi AI coding assistant tuân thủ đúng kiến trúc `< 100 MiB RAM` và `GOAMD64=v1`:

* **Rule Files:**
  * [AGENTS.md](./AGENTS.md) — Nguồn chân lý duy nhất (SSOT) cho Antigravity, Gemini CLI, Codex, OpenCode.
  * [CLAUDE.md](./CLAUDE.md) — Import `@AGENTS.md` kèm hướng dẫn riêng cho Claude Code.
  * [GEMINI.md](./GEMINI.md) — Hướng dẫn tối ưu ngữ cảnh cho Gemini CLI / Antigravity.
  * [.cursor/rules/harness-agent.mdc](./.cursor/rules/harness-agent.mdc) — Rule tự động cho Cursor.
* **Project Skills** (canonical tại `.agents/skills/` và đồng bộ sang `.claude/skills/` qua [scripts/sync-skills.ps1](./scripts/sync-skills.ps1)):
  * `go-p6200-build` — Cross-compile `GOAMD64=v1 CGO_ENABLED=0`, test `-race`, `golangci-lint`.
  * `mcp-server-dev` — Phát triển 3 MCP servers `stdio`, giữ sạch `os.Stdout`, pre-filtering JSON.
  * `sqlite-lowmem-ops` — Migration SQLite `modernc.org/sqlite`, `PRAGMA` giảm RAM, dedup & backup.
  * `homeserver-deploy` — Deploy atomic symlink, `systemd`, Cloudflare Tunnel & rollback trên `homeserver310306`.
  * `security-audit-agent` — Kiểm tra HMAC webhook, Discord RBAC, delimiter chống prompt injection & cô lập `env`.

---

## Lộ trình chuẩn bị & khởi tạo đề xuất

1. **Chuẩn bị hạ tầng & tài khoản:** Tạo Discord Bot Token, lấy 9Router API key/endpoint, chuẩn bị Jira API Token, Lark App ID/Secret, GitHub/GitLab Webhook Secret.
2. **Dựng môi trường Dev Windows:** Theo hướng dẫn tại [03-dev-environment-setup.md](./docs/03-dev-environment-setup.md).
3. **Khởi tạo khung Monorepo Go:** Theo cấu trúc tại [02-project-structure-and-conventions.md](./docs/02-project-structure-and-conventions.md) và cấu hình `go.mod` theo [01-tech-stack-and-dependencies.md](./docs/01-tech-stack-and-dependencies.md).
4. **Phát triển độc lập từng MCP Server:** Kiểm thử từng binary (`mcp-jira`, `mcp-lark`, `mcp-git-sys`) bằng MCP Inspector và Golden JSON payloads trước khi nối vào ReAct Loop.
5. **Triển khai & tự động hóa lên `homeserver310306`:** Thiết lập `systemd`, Cloudflare Tunnel và GitHub Actions theo [08-homeserver-deployment-and-networking.md](./docs/08-homeserver-deployment-and-networking.md) và [09-cicd-and-release-pipeline.md](./docs/09-cicd-and-release-pipeline.md).
