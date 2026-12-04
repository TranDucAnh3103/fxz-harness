---
name: go-p6200-build
description: >-
  Builds, lints, tests, and cross-compiles the 4 Go static binaries
  (harness-agent, mcp-jira, mcp-lark, mcp-git-sys) specifically for the
  Intel Pentium P6200 homeserver (GOAMD64=v1, CGO_ENABLED=0) within the
  <100 MiB RAM budget. Use when compiling, adding Go dependencies, tuning GC,
  or updating CI build pipelines.
---

# Go Build & Tuning for Intel Pentium P6200

Target server `homeserver310306` runs an Intel Pentium P6200 (Arrandale x86_64) **without AVX or SSE4.x**, with 3.51 GiB total RAM.

## Mandatory Build Rules

1. **Always set `GOAMD64=v1` and `CGO_ENABLED=0`** when compiling Linux binaries. Using `GOAMD64=v2+` or CGO native libraries compiled with modern flags causes `SIGILL` crashes on P6200.
2. **Strip debug symbols** with `-trimpath -ldflags="-s -w"` to minimize binary size and page-cache footprint.
3. **Avoid bloated dependencies:** Check [01-tech-stack-and-dependencies.md](../../../docs/01-tech-stack-and-dependencies.md) before adding any third-party package. Prefer `stdlib` (`net/http`, `log/slog`, `encoding/json`).

## Steps

1. Run formatting and static analysis:
   ```powershell
   gofmt -l .
   go vet ./...
   golangci-lint run ./...
   ```
2. Run offline unit and integration tests with race detection:
   ```powershell
   go test -race -count=1 ./...
   ```
3. Cross-compile all 4 static binaries for `homeserver310306`:
   ```powershell
   $env:GOOS="linux"; $env:GOARCH="amd64"; $env:GOAMD64="v1"; $env:CGO_ENABLED="0"
   go build -trimpath -ldflags="-s -w" -o dist/linux-amd64/harness-agent ./cmd/agent
   go build -trimpath -ldflags="-s -w" -o dist/linux-amd64/mcp-jira ./cmd/mcp-jira
   go build -trimpath -ldflags="-s -w" -o dist/linux-amd64/mcp-lark ./cmd/mcp-lark
   go build -trimpath -ldflags="-s -w" -o dist/linux-amd64/mcp-git-sys ./cmd/mcp-git-sys
   ```

## Validation

* Verify all 4 binaries exist in `dist/linux-amd64/` and no `CGO` shared library dependencies were introduced.
* On Linux target, confirm binary runs without `SIGILL` via `./harness-agent -version` and `ldd ./harness-agent` prints `not a dynamic executable` (or `statically linked`).
