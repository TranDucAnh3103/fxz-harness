---
name: mcp-server-dev
description: >-
  Implements, pre-filters, and tests the three Go stdio MCP servers
  (mcp-jira, mcp-lark, mcp-git-sys) and the mcpclient process manager.
  Use when adding MCP tools, writing JSON pre-filters, debugging JSON-RPC 2.0
  stdio framing, or testing servers with MCP Inspector.
---

# MCP Server Development & Pre-filtering

Reference contract: [05-mcp-servers-specification.md](../../../docs/05-mcp-servers-specification.md).

## Hard Protocol Rules

1. **Protect `os.Stdout`:** `os.Stdout` is 100% reserved for JSON-RPC 2.0 NDJSON frames. NEVER use `fmt.Print*` or log to `stdout` inside `cmd/mcp-*` or `internal/mcpservers/*`. Configure `slog` to write exclusively to `os.Stderr`.
2. **Isolate Packages:** `internal/mcpservers/*` MUST NOT import `internal/store`, `internal/agent`, `internal/llm`, or `internal/channel/*`.
3. **Aggressive Pre-filtering:** Strip redundant metadata inside the MCP server before returning tool output:
   * `mcp-jira`: pass `?fields=...` to Jira API, convert Atlassian `ADF` to compact Markdown, cap `description` at `800` chars.
   * `mcp-lark`: convert Unix timestamps to `Asia/Ho_Chi_Minh` strings, strip color/avatar/recurrence bloat, manage `tenant_access_token` with `sync.Mutex`.
   * `mcp-git-sys`: skip lockfiles (`go.sum`, `package-lock.json`, `*.min.*`, binaries), cap `120` lines/file and `12 KB` total diff, use `_linux.go` / `_windows.go` build tags for `sys_vitals`.
4. **Bound HTTP Reads:** Wrap every `resp.Body` with `io.LimitReader(resp.Body, 2<<20)` and close it immediately (`bodyclose`).

## Steps

1. Add or update the tool schema and handler in `internal/mcpservers/<server>/`.
2. Add a Golden JSON fixture under `testdata/<server>/` (with secrets redacted) and write a table-driven test asserting exact compact output and byte limits.
3. Build locally and test interactively with MCP Inspector:
   ```powershell
   task inspect:jira   # or go build & npx @modelcontextprotocol/inspector ./bin/mcp-jira.exe
   ```

## Validation

* `go test -race -count=1 ./internal/mcpservers/... ./internal/mcpclient/...` passes.
* Running the binary directly and sending an `initialize` JSON-RPC request returns valid JSON on `stdout` with zero non-JSON lines mixed in.
