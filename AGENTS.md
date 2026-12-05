# AGENTS.md — Harness Agent Project Rules (Single Source of Truth)

This file is the canonical instruction set for all AI coding agents (Antigravity, Gemini CLI, Claude Code, Codex, Cursor) working in `f:\Build\Harness-agent\fxz-harness`.

## 1. Project Mission & Multi-Repo Workspace (`f:\Build\Harness-agent`)

```text
f:\Build\Harness-agent\
├── fxz-harness\   # Main repo (TranDucAnh3103/fxz-harness): 3 MCP Go servers + webhook-bridge + deploy + docs
├── picoclaw\      # Fork (fork-persional/picoclaw -> upstream sipeed/picoclaw): Go Agent + Discord Bot + ReAct
└── 9router-go\    # Fork (fork-persional/9router-go -> upstream luqman-v1/9router-go): Go LLM Router (:20128, no-AVX)
```

Build **Personal AI Agent & Notification Hub (`harness-agent`)** running 24/7 on a resource-constrained Linux homeserver (`homeserver310306` — Acer Aspire 5733Z).

* **Core Agent + Discord Bot + ReAct + Cron = `fork-persional/picoclaw` (`../picoclaw`):**
  * Built from source with `GOAMD64=v1 CGO_ENABLED=0` via `task build:picoclaw` or `deploy/scripts/build-picoclaw.sh`.
  * Handles Discord Gateway WebSocket (`channels.discord` + `allow_from`), ReAct tool-calling loop (`pkg/agent`), Cron jobs, and LLM routing to local **9Router** (`http://127.0.0.1:20128/v1`).
  * Configured via `configs/picoclaw/config.example.json` and `picoclaw-workspace/` (`AGENTS.md`, `HEARTBEAT.md`).
* **Custom Go Monorepo (`TranDucAnh3103/fxz-harness` -> 4 static binaries):**
  1. `cmd/webhook-bridge` -> `webhook-bridge` (HTTP receiver on `127.0.0.1:8090` for GitHub/GitLab PR webhooks, HMAC/Token verify, SQLite dedup, 9Router summary, Discord push, `/healthz`, `/metrics`).
  2. `cmd/mcp-jira` -> `mcp-jira` (stdio MCP server with Jira pre-filtering).
  3. `cmd/mcp-lark` -> `mcp-lark` (stdio MCP server for Lark Calendar/Tasks with token cache & pre-filtering).
  4. `cmd/mcp-git-sys` -> `mcp-git-sys` (stdio MCP server for Git PR diff filtering + `homeserver310306` vitals & tunnel logs).

## 2. Non-Negotiable Hardware & Architecture Constraints

Target host: `homeserver310306` (`100.123.94.61` via Tailscale, Ubuntu 24.04.5 LTS, user `stephen`).

1. **CPU Compatibility (`GOAMD64=v1`):** Intel Pentium P6200 (2C/2T @ 2.13 GHz) **does NOT support AVX or SSE4.x**.
   * All Linux production builds (`fxz-harness`, `picoclaw`, AND `9router-go`) **MUST** use `GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0`.
2. **Memory Budget & Default-Off Policy:** Physical RAM is 3.51 GiB shared with MySQL, MongoDB 4.4, WaveLink, MemoStack, and NodePilot.
   * All 3 MCP servers (`jira`, `lark`, `git-sys`) and `webhook-bridge` start **DISABLED by default**.
   * Enable at most **1–2 MCP servers concurrently** (`MAX_ACTIVE_MCPS=2`) to prevent RAM exhaustion.
   * Cap HTTP body reads (`<= 1 MiB` for webhooks, `<= 2 MiB` for API responses) using `io.LimitReader` / `http.MaxBytesReader`.
3. **Unified Homeserver Root (`/opt/harness-agent/`):** Keep ALL service binaries, configs (`config/`), runtime data (`data/`), and backups for `9router-go`, `picoclaw`, `webhook-bridge`, and MCPs inside `/opt/harness-agent/`. Never use Docker for the Agent layer.
4. **No Local Vector DB:** Use Pure-Go SQLite (`modernc.org/sqlite`) with `WAL`, `mmap_size=0`, `cache_size=-4000` (4 MiB), `temp_store=FILE`.
5. **Pre-filtering at MCP Layer:** Strip bloated JSON metadata (Jira `customfield_*`, avatars, Lark metadata, lockfiles/minified assets in Git diffs) inside the MCP server before returning observations to the LLM.
6. **Port Allocation:** Bind `webhook-bridge` to `127.0.0.1:8090`, `picoclaw` gateway to `127.0.0.1:18790`, and `9router-go` to `127.0.0.1:20128`. Never conflict with `22`, `80`, `3306`, `8080` (WaveLink), `8088` (MemoStack), `17880` (NodePilot).

## 3. Strict Package Boundaries

* `internal/mcpservers/*` MUST NOT import `internal/store` or `internal/webhook`.
* `internal/mcpproto` MUST remain zero-dependency stdlib JSON-RPC 2.0 over `stdio`.
* Use OS build tags (`*_linux.go`, `*_windows.go`) for `sys_vitals` so local Windows development never breaks on `/proc/*` or `systemctl`.

## 4. Coding & Protocol Standards

* **MCP `stdio` Safety:** In `cmd/mcp-*` and `internal/mcpservers/*`, `os.Stdout` is **100% reserved for JSON-RPC 2.0 NDJSON frames**. Never call `fmt.Print*` or log to `stdout`; all `slog` output MUST go to `os.Stderr`.
* **Context & Error Wrapping:** Pass `ctx context.Context` as the first parameter for all I/O. Wrap errors with `fmt.Errorf("context: %w", err)`. Never ignore returned errors (`errcheck` enabled).
* **Resource Hygiene:** Always close `resp.Body` (`bodyclose` enabled) and DB rows/statements.
* **Security:**
  * Verify GitHub webhooks via HMAC-SHA256 (`X-Hub-Signature-256`) and GitLab via constant-time token comparison.
  * Enforce `allow_from` in PicoClaw Discord config for owner-only access.
  * Wrap untrusted external content (PR diffs, Jira descriptions/comments) in `<untrusted_external_data>` delimiters in LLM prompts.
  * Pass only per-server API credentials in PicoClaw `tools.mcp.servers.<name>.env`.
  * Never commit `.env`, `secrets.env`, `config.json` with real tokens, or `.db` files.

## 5. Standard Verification Commands

```powershell
# Format & lint
gofmt -l .
go vet ./...

# Test (offline, with race detector)
go test -race -count=1 ./...

# Verify Linux Pentium P6200 cross-compile
$env:GOOS="linux"; $env:GOARCH="amd64"; $env:GOAMD64="v1"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags="-s -w" -o dist/linux-amd64/webhook-bridge ./cmd/webhook-bridge
```

## 6. Git Workflow, Commit & Branch Rules (Husky + GitHub Protection)

* **Protected Branch:** `main` is protected both locally (`.husky/pre-commit`, `.husky/pre-push`) and on GitHub (PR required + `verify` & `pr-policy` CI checks). Never commit or push directly to `main`.
* **Allowed Branch Names:** `feat/*`, `fix/*`, `chore/*`, `docs/*`, `refactor/*`, `perf/*`, `test/*`, `ci/*`, `build/*`, `hotfix/*`, `release/vX.Y.Z` (lowercase alphanumeric, `.`, `_`, `-`).
* **Conventional Commits (Commitlint):** `<type>(<optional-scope>): <lowercase description>` (`feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`), max 100 chars.

## 7. Available Project Skills

Load the relevant skill from `.agents/skills/` (or `.claude/skills/`) before performing specialized tasks:
* `go-p6200-build`
* `mcp-server-dev`
* `sqlite-lowmem-ops`
* `homeserver-deploy`
* `security-audit-agent`
