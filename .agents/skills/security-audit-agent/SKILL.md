---
name: security-audit-agent
description: >-
  Audits and enforces security controls for harness-agent: webhook HMAC/token
  verification, Discord RBAC allowlists, prompt injection delimiters, MCP child
  env isolation, and secret hygiene. Use when modifying internal/webhook/*,
  internal/channel/discord/*, internal/agent/prompt.go, or internal/mcpclient/*.
---

# Agent Security Audit Checklist

Reference spec: [10-security-observability-and-runbook.md](../../../docs/10-security-observability-and-runbook.md).

## Mandatory Security Controls

1. **Webhook Verification (`internal/webhook/verify.go`):**
   * GitHub: Verify `X-Hub-Signature-256` against raw request body using `crypto/hmac` + `hmac.Equal`.
   * GitLab: Verify `X-Gitlab-Token` using `subtle.ConstantTimeCompare`.
   * Limit request bodies with `http.MaxBytesReader(w, r.Body, 1<<20)` (1 MiB) before reading.
2. **Discord RBAC (`internal/channel/discord/auth.go`):**
   * Check `DISCORD_OWNER_IDS` allowlist on every Slash Command, button interaction, and message trigger. Reject unauthorized users before touching Agent or MCP tools.
3. **Prompt Injection Defense (`internal/agent/prompt.go`):**
   * Wrap all external untrusted payloads (GitHub/GitLab PR titles, bodies, diffs, Jira descriptions/comments, Lark events) inside `<untrusted_external_data source="...">...</untrusted_external_data>`.
   * Never expose an arbitrary shell-execution MCP tool.
   * Keep write/mutation tools (`jira_add_comment`) disabled by default or gated behind explicit owner confirmation.
4. **MCP Process Env Isolation (`internal/mcpclient/process.go`):**
   * Construct `cmd.Env` explicitly per child binary: `mcp-jira` receives only `JIRA_*`; `mcp-lark` receives only `LARK_*`; `mcp-git-sys` receives only `GITHUB_TOKEN`, `GITLAB_TOKEN`, and `TUNNEL_LOG_PATHS`. Never leak `DISCORD_BOT_TOKEN`, `LLM_API_KEY`, or `GITHUB_WEBHOOK_SECRET` to child processes.
5. **Network & Secrets:**
   * Bind HTTP server strictly to `127.0.0.1`, never `0.0.0.0`.
   * If using Cloudflare Named Tunnel, expose only `/webhooks/(github|gitlab)` externally and block `/healthz` and `/metrics` from Internet access.
   * Never log `Authorization` headers, API keys, or webhook secrets via `slog`.

## Validation

* Run unit tests for invalid/missing webhook signatures, oversized payloads (`> 1 MiB`), and unauthorized Discord user IDs.
* Run `govulncheck ./...` and inspect `git diff` to verify no secrets or `.env` files are staged.
