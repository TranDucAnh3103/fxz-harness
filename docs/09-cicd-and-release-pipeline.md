# 09. Quy trình CI/CD, Chiến lược Testing & Rollback

Tài liệu này thiết kế toàn bộ vòng đời tích hợp liên tục (CI), kiểm thử tự động và triển khai liên tục (CD) lên `homeserver310306` mà **không dùng Docker image / GHCR** (giảm 100% chi phí kéo image và dọn rác overlayfs như trên WaveLink/MemoStack).

---

## 1. Chiến lược Testing (Testing Pyramid)

Vì hệ thống tương tác với nhiều API ngoài (9Router, Jira, Lark, GitHub, Discord), ta chia làm 4 tầng test chạy hoàn toàn offline trong CI:

| Tầng Test | Vị trí | Công cụ | Mục tiêu |
| :--- | :--- | :--- | :--- |
| **1. Unit Tests** | `internal/*/*_test.go` | `testing` + `go test -race` | Logic ReAct loop guardrails, HMAC signature verify, dedup logic, JWT/token refresh, UTF-8 chunking Discord, cron parsing |
| **2. Golden JSON Pre-filter Tests** | `internal/mcpservers/*` + `testdata/` | Golden payload files thật (đã ẩn thông tin nhạy cảm) | Đảm bảo `mcp-jira`, `mcp-lark`, `mcp-git-sys` lọc sạch metadata rác và cắt diff đúng hạn mức byte |
| **3. SQLite Integration Tests** | `internal/store/*_test.go` | `t.TempDir()` + `modernc.org/sqlite` | Test migration `001_init.sql`, chống trùng lặp `delivery_id`, retry outbox, retention cleanup |
| **4. End-to-End MCP stdio Test** | `internal/mcpclient/*_test.go` | Compile binary thật hoặc mock `httptest.Server` | Đảm bảo JSON-RPC 2.0 `initialize` -> `tools/list` -> `tools/call` qua `stdin`/`stdout` hoạt động chuẩn, `stderr` không làm hỏng pipe |

---

## 2. Pipeline CI (`.github/workflows/ci.yml`)

Kích hoạt mỗi khi tạo **Pull Request** hoặc **push vào nhánh `main`**:

```yaml
name: CI

on:
  push:
    branches: [main]
  pull_request:
    branches: [main]

jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-go@v5
        with:
          go-version: "1.24"
          cache: true

      - name: Check formatting (gofmt)
        run: |
          unformatted=$(gofmt -l .)
          if [ -n "$unformatted" ]; then
            echo "Unformatted files:"
            echo "$unformatted"
            exit 1
          fi

      - name: Run go vet & tests with race detector
        run: |
          go vet ./...
          go test -race -count=1 ./...

      - name: Run golangci-lint
        uses: golangci/golangci-lint-action@v6
        with:
          version: latest

      - name: Run govulncheck
        run: |
          go install golang.org/x/vuln/cmd/govulncheck@latest
          govulncheck ./...

      - name: Verify cross-compile for Pentium P6200 (GOAMD64=v1)
        env:
          GOOS: linux
          GOARCH: amd64
          GOAMD64: v1
          CGO_ENABLED: "0"
        run: |
          mkdir -p dist
          go build -trimpath -ldflags="-s -w" -o dist/harness-agent ./cmd/agent
          go build -trimpath -ldflags="-s -w" -o dist/mcp-jira ./cmd/mcp-jira
          go build -trimpath -ldflags="-s -w" -o dist/mcp-lark ./cmd/mcp-lark
          go build -trimpath -ldflags="-s -w" -o dist/mcp-git-sys ./cmd/mcp-git-sys
```

---

## 3. Pipeline CD & Triển khai lên `homeserver310306`

Khác với server có IP Public, `homeserver310306` nằm sau NAT nhà mạng và chỉ cho phép SSH qua **Tailscale (`100.123.94.61`)**. Do đó có 2 phương án CD sạch sẽ để lựa chọn:

### Phương án 1 (Khuyến nghị - Tự động hoàn toàn): GitHub Actions + Ephemeral Tailscale Node
Khi push tag phiên bản (vd `v0.1.0`) hoặc merge vào `main`:
1. **Job `build-release`:** Biên dịch 4 static binaries (`GOAMD64=v1 CGO_ENABLED=0`), inject version qua `-ldflags`, đóng gói thành `harness-agent-<version>-linux-amd64.tar.gz` + file `checksums.txt`, upload lên **GitHub Releases**.
2. **Job `deploy-homeserver` (cần bước CI pass):**
   * Kết nối runner tạm thời vào Tailnet qua `tailscale/github-action@v3` (dùng Tailscale OAuth Client chỉ có quyền SSH tới tag `tag:homeserver`, hết hạn ngay khi job kết thúc).
   * Dùng `scp` chuyển gói `.tar.gz` lên `/opt/harness-agent/releases/<version>/`.
   * Chạy lệnh atomic swap & kiểm tra sức khỏe qua SSH (`deploy/scripts/activate-release.sh <version>`).

### Phương án 2 (Tối giản - Không cần cấp quyền Tailscale cho GitHub Actions): Build trên GitHub Release + Kéo về từ Windows/Server
Nếu bạn muốn giữ 100% kiểm soát việc deploy thủ công giống quy trình `ssh homeserver "~/redeploy-wavelink.sh"` hiện tại:
1. GitHub Actions chỉ build & đẩy `.tar.gz` lên **GitHub Releases**.
2. Trên `homeserver310306` đặt sẵn script `~/redeploy-harness.sh` (tải bản release mới nhất từ GitHub bằng `curl` hoặc `gh release download`, kiểm tra SHA256, giải nén, swap symlink và restart `systemd`).
3. Từ máy Windows, bạn chỉ cần chạy 1 lệnh:
   ```powershell
   ssh homeserver "~/redeploy-harness.sh"
   ```
   *(Hoặc đặt thêm `systemd timer` trên server tự kiểm tra GitHub Release mới mỗi 5 phút — hoạt động giống Watchtower nhưng tiêu tốn 0 MB RAM khi idle).*

---

## 4. Cơ chế Atomic Swap & Auto-Rollback (`activate-release.sh`)

Dù chọn Phương án 1 hay 2, bước kích hoạt trên server luôn tuân theo quy trình an toàn sau để đảm bảo **không bao giờ chết trắng dịch vụ** khi bản mới bị lỗi:

```bash
#!/usr/bin/env bash
set -euo pipefail

VERSION="$1"
BASE_DIR="/opt/harness-agent"
NEW_REL="$BASE_DIR/releases/$VERSION"
PREV_REL="$(readlink -f "$BASE_DIR/current" || true)"

# 1. Kiểm tra binary chạy được (bắt lỗi thiếu quyền hoặc sai kiến trúc)
"$NEW_REL/bin/harness-agent" -version

# 2. Swap symlink nguyên tử
ln -sfn "$NEW_REL" "$BASE_DIR/current.tmp"
mv -Tf "$BASE_DIR/current.tmp" "$BASE_DIR/current"

# 3. Khởi động lại service
sudo systemctl restart harness-agent.service

# 4. Chờ healthcheck tối đa 15 giây
for i in $(seq 1 15); do
  if curl -fsS http://127.0.0.1:8090/healthz >/dev/null 2>&1; then
    echo "Deploy $VERSION thành công!"
    # Giữ lại 3 bản release gần nhất, xóa bản cũ hơn cho gọn ổ cứng
    ls -1dt "$BASE_DIR"/releases/* | tail -n +4 | xargs -r rm -rf
    exit 0
  fi
  sleep 1
done

# 5. Tự động Rollback nếu bản mới không qua được /healthz
echo "Healthcheck thất bại! Đang rollback về $PREV_REL..."
if [ -n "$PREV_REL" ] && [ -d "$PREV_REL" ]; then
  ln -sfn "$PREV_REL" "$BASE_DIR/current.tmp"
  mv -Tf "$BASE_DIR/current.tmp" "$BASE_DIR/current"
  sudo systemctl restart harness-agent.service
fi
exit 1
```

---

## 5. Bảo vệ nhánh `main`, Quy luật Commit & Giới hạn nhánh Push (Husky + GitHub)

Quy trình kiểm soát chất lượng được khóa ở **2 lớp** (Local Developer Machine + GitHub Server-Side):

### 5.1. Lớp Local (Husky v9 + Commitlint)
Cài đặt khi clone repo bằng `npm install` (chạy `husky` tự động qua `prepare` script; `node_modules/` đã nằm trong `.gitignore`):
* **`.husky/commit-msg`:** Kiểm tra message bằng `@commitlint/config-conventional` (`feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`; tiêu đề chữ thường, `<= 100` ký tự).
* **`.husky/pre-commit`:** Chặn commit trực tiếp trên `main`/`master`, chặn stage file bí mật (`.env`, `secrets.env`, `*.db`, `*.key`), kiểm tra `gofmt` và `go vet ./...` trên code Go đang stage.
* **`.husky/pre-push`:**
  * Chặn push trực tiếp hoặc xóa nhánh `main`/`master`.
  * Chỉ cho phép push nhánh khớp quy tắc: `feat/*`, `fix/*`, `chore/*`, `docs/*`, `refactor/*`, `perf/*`, `test/*`, `ci/*`, `build/*`, `hotfix/*`, `release/vX.Y.Z`.
  * Chạy `gofmt -l .`, `go vet ./...` và `go test -count=1 ./...` trước khi đẩy lên remote.

### 5.2. Lớp Server-Side (GitHub Branch Protection + PR Guard)
* **Branch Protection trên `main`:** Bắt buộc tạo Pull Request (`enforce_admins: true`), chặn force-push và xóa nhánh, bắt buộc 2 status checks (`verify` từ `ci.yml` và `pr-policy` từ `pr-guard.yml`) PASS và nhánh được cập nhật mới nhất với `main` trước khi merge.
* **`.github/workflows/pr-guard.yml`:** Kiểm tra tên nhánh nguồn và tiêu đề PR theo chuẩn Conventional Commits ngay trên GitHub.
