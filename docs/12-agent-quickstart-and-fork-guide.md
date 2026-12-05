# Hướng dẫn Cài đặt & Triển khai Tự động cùng AI Agent (`fxz-harness`)

Tài liệu này là **Sổ tay thực thi chuẩn (Agent Playbook)** dành cho bất kỳ ai clone repository `TranDucAnh3103/fxz-harness` về máy và muốn AI Coding Agent (**Antigravity, Claude Code, Codex, Cursor, Gemini CLI**) tự động dẫn dắt, fork các repo thành phần, cấu hình Discord, build và cài đặt lên VPS / Home Server riêng của người đó.

> **[QUY TẮC BẮT BUỘC VỀ FORK]**
> Khi hỗ trợ người dùng mới cài đặt từ `fxz-harness`, AI Agent **TUYỆT ĐỐI KHÔNG** dùng lại `fork-persional/picoclaw`, `fork-persional/9router-go`, hay bất kỳ Guild ID / Channel ID / Server IP cá nhân nào của tác giả gốc.
> **Mỗi người dùng PHẢI chọn nơi fork `sipeed/picoclaw` và `luqman-v1/9router-go` vào tài khoản hoặc Organization GitHub của chính họ trước khi build và triển khai.**

---

## Kiến trúc tổng thể (3 Repository)

Khi hoàn tất setup cho người dùng mới, workspace cục bộ có cấu trúc như sau:

```text
<WORKSPACE_ROOT>/
├── fxz-harness/   # 6 binaries + configs + deploy + scripts (clone từ TranDucAnh3103/fxz-harness hoặc fork riêng)
├── picoclaw/      # Fork RIÊNG của người dùng từ upstream sipeed/picoclaw (+ FXZ Discord slash/modal patch)
└── 9router-go/    # Fork RIÊNG của người dùng từ upstream luqman-v1/9router-go (Go LLM API Router cổng 20128)
```

| Binary | Nguồn | Vai trò |
| :--- | :--- | :--- |
| `9router` | Fork riêng từ `luqman-v1/9router-go` | Proxy xoay vòng LLM API key/OAuth (`127.0.0.1:20128`) |
| `picoclaw` | Fork riêng từ `sipeed/picoclaw` + FXZ patch | Gateway Discord, 53 slash commands, popup modal ẩn, ReAct, Cron, MCP client |
| `webhook-bridge` | `fxz-harness/cmd/webhook-bridge` | HTTP webhook GitHub/GitLab + PR Notify Watcher (không tốn token review) + YouTube/Quota Watcher + BootReporter + Tailscale Link Portal (`:8090`, `:8091`) |
| `mcp-state` | `fxz-harness/cmd/mcp-state` | SQLite Pure-Go: ghi chú, adaptive memory (`MEMORY.md`), watched PRs |
| `mcp-git-sys` | `fxz-harness/cmd/mcp-git-sys` | GitHub/GitLab PR metadata, thời tiết Open-Meteo, kiểm tra RAM/systemd/Docker/Tunnels |
| `mcp-jira` | `fxz-harness/cmd/mcp-jira` | Tích hợp Jira Cloud (tùy chọn) |
| `mcp-lark` | `fxz-harness/cmd/mcp-lark` | Tích hợp Lark Base / Bitable (tùy chọn) |
| `mcp-ecosystem` | `fxz-harness/cmd/mcp-ecosystem` | Vault mã hóa AES-256-GCM + Root PIN 6 số, NodePilot, WaveLink, YouTube OAuth, MemoStack, 9Router Quota |

---

## Phase 0 — Phỏng vấn Người dùng trước khi chạm vào Code / VPS

Khi người dùng bảo *"cài FXZ harness giúp tôi"* hoặc *"setup repo này lên VPS"*, AI Agent **PHẢI** hỏi rõ 5 nhóm thông tin sau (bằng `ask_question` hoặc danh sách câu hỏi ngắn):

1. **Nơi lưu Fork `picoclaw` & `9router-go` (Bắt buộc):**
   - Tài khoản GitHub cá nhân của bạn (`<YOUR_GITHUB_USER>`) hay một Organization cụ thể (`<YOUR_ORG>`)?
   - Agent có thể dùng `gh repo fork` tự động tạo 2 repo fork cho bạn vào tài khoản/org đó không?
   - *(Khuyến nghị cũng fork `TranDucAnh3103/fxz-harness` nếu bạn muốn tự chỉnh prompt/code sau này.)*
2. **Thông tin VPS / Home Server đích:**
   - Hệ điều hành (khuyến nghị Ubuntu 22.04/24.04 hoặc Debian 12).
   - Hostname / IP SSH (khuyến nghị cài **Tailscale** trước để có IP nội bộ riêng dạng `100.x.y.z` cho Link Portal).
   - CPU có hỗ trợ AVX hay không? Agent chạy trên VPS: `uname -m` và `grep -o avx /proc/cpuinfo | head -n1`
     - Nếu rỗng (CPU đời cũ như Pentium P6200, Celeron, Atom): build với `GOAMD64=v1`.
     - Nếu có `avx` (VPS hiện đại x86_64): build chuẩn `GOARCH=amd64` (hoặc `GOARCH=arm64` nếu ARM64 VPS).
   - RAM khả dụng (tối thiểu khuyến nghị `>= 1 GiB` trống cho bộ 8 binary Go gọn nhẹ ~150 MiB).
3. **Discord Server & Bot:**
   - Guild ID (Server ID) của Discord server bạn muốn gắn bot.
   - Discord User ID của bạn (chủ sở hữu duy nhất được phép chạy lệnh `allow_from`).
   - Discord Bot Token (tạo tại [Discord Developer Portal](https://discord.com/developers/applications) — xem hướng dẫn bật quyền ở Phase 4).
4. **Nhà cung cấp LLM trong `9router-go`:**
   - Bạn muốn nối `9router` với provider nào (Gemini / Antigravity / OpenAI / Anthropic / OpenRouter / Groq)?
5. **Các module tùy chọn muốn bật:**
   - **Thời tiết:** Các khu vực mặc định (vd: `Hà Nội`, `Quận 1, TP.HCM`).
   - **GitHub PR Watcher (Chỉ thông báo PR/commit mới, không review code):** Cần đăng nhập `gh auth login` trên VPS.
   - **Jira Cloud:** Base URL, Email, API Token (nếu dùng `/jira`).
   - **Lark Base:** App ID, App Secret, Wiki Token, Table ID (nếu dùng `/lark`).
   - **Hệ sinh thái cá nhân (tùy chọn):** WaveLink, MemoStack, NodePilot, YouTube Data API v3 OAuth 2.0 Client ID/Secret.

---

## Phase 1 — Fork & Chuẩn bị 3 Repository

Agent kiểm tra `gh auth status` trên máy dev, sau đó hỏi xác nhận và fork vào `<FORK_OWNER>` mà người dùng vừa chọn ở Phase 0:

```bash
# Đứng tại thư mục cha chứa fxz-harness (vd: cd /path/to/workspace)

# 1. Fork & clone 9router-go vào tài khoản/org của chính người dùng
gh repo fork luqman-v1/9router-go --clone=true
# Hoặc fork vào một Org cụ thể:
# gh repo fork luqman-v1/9router-go --org <YOUR_ORG> --clone=true

# 2. Fork & clone picoclaw vào tài khoản/org của chính người dùng
gh repo fork sipeed/picoclaw --clone=true
# Hoặc fork vào Org:
# gh repo fork sipeed/picoclaw --org <YOUR_ORG> --clone=true
```

### Áp dụng FXZ Discord Slash Command, Modal & Policy Patch lên Fork `picoclaw` của bạn

Upstream `sipeed/picoclaw` chưa có bộ 53 Discord Slash Commands, popup Modal ẩn mật khẩu/PIN, cơ chế che mật khẩu trên kênh chat (`[ĐÃ ẨN]`), và `FXZ_DISCORD_POLICY_FILE` (giới hạn lệnh theo từng kênh).

Agent thực hiện một trong hai cách sau **với fork `picoclaw` của chính người dùng** (không push lên `fork-persional/picoclaw`):

* **Cách A (Khuyến nghị — Sync trực tiếp branch/patch từ `fork-persional/picoclaw` sang fork của bạn để giữ commit history):**
  ```bash
  cd picoclaw
  git remote add fxz-ref https://github.com/fork-persional/picoclaw.git
  git fetch fxz-ref main
  git checkout -b fxz-discord-integration
  git merge fxz-ref/main   # hoặc kiểm tra diff: git diff origin/main..fxz-ref/main
  git push -u origin fxz-discord-integration
  ```
* **Cách B (Cherry-pick sạch cho dev):** Xem các file khác biệt trong `pkg/channels/discord/` (`slash_commands.go`, `modals.go`, `modals_test.go`, `discord.go`) giữa upstream `sipeed/picoclaw` và `fxz-ref/main`, review rồi commit vào nhánh riêng trên fork của người dùng.

---

## Phase 2 — Build & Cross-Compile Toàn bộ Binary

Chọn cờ biên dịch phù hợp CPU VPS từ Phase 0:
- CPU cũ không có AVX (`grep -o avx /proc/cpuinfo` rỗng): thêm `GOAMD64=v1`.
- CPU x86_64 hiện đại: bỏ `GOAMD64=v1` (mặc định `v1`, có thể giữ `GOAMD64=v1` để chạy ổn định trên mọi VPS x86_64!).
- ARM64 VPS (`aarch64`): đổi `GOARCH=arm64` và bỏ `GOAMD64`.

```bash
# Ví dụ build cho Linux x86_64 tương thích rộng (bao gồm cả CPU no-AVX)
export GOOS=linux
export GOARCH=amd64
export GOAMD64=v1
export CGO_ENABLED=0

VERSION="v0.4.2"
mkdir -p ./dist/linux-amd64

# 1. Build 6 binaries của fxz-harness (đứng trong fxz-harness/)
COMMIT=$(git rev-parse --short HEAD)
LDFLAGS="-s -w -X github.com/tranducanh3103/harness-agent/internal/pkg/version.Version=${VERSION} -X github.com/tranducanh3103/harness-agent/internal/pkg/version.GitCommit=${COMMIT}"

go build -trimpath -ldflags="$LDFLAGS" -o ./dist/linux-amd64/webhook-bridge ./cmd/webhook-bridge
go build -trimpath -ldflags="-s -w" -o ./dist/linux-amd64/mcp-jira      ./cmd/mcp-jira
go build -trimpath -ldflags="-s -w" -o ./dist/linux-amd64/mcp-lark      ./cmd/mcp-lark
go build -trimpath -ldflags="-s -w" -o ./dist/linux-amd64/mcp-git-sys   ./cmd/mcp-git-sys
go build -trimpath -ldflags="-s -w" -o ./dist/linux-amd64/mcp-state     ./cmd/mcp-state
go build -trimpath -ldflags="-s -w" -o ./dist/linux-amd64/mcp-ecosystem ./cmd/mcp-ecosystem

# 2. Build picoclaw từ fork RIÊNG của người dùng (../picoclaw)
(
  cd ../picoclaw
  go build -trimpath -tags "goolm,stdjson" -ldflags="-s -w" \
    -o ../fxz-harness/dist/linux-amd64/picoclaw ./cmd/picoclaw
)

# 3. Build 9router từ fork RIÊNG của người dùng (../9router-go)
(
  cd ../9router-go
  go build -trimpath -ldflags="-s -w" \
    -o ../fxz-harness/dist/linux-amd64/9router ./cmd/9router
)
```

---

## Phase 3 — Chuẩn bị Hạ tầng VPS & `systemd`

### 3.1 Tạo cây thư mục chuẩn trên VPS

```bash
sudo mkdir -p /opt/harness-agent/{releases/v0.4.2/bin,config,data/picoclaw-workspace/memory,secrets}
sudo chown -R $USER:$USER /opt/harness-agent
chmod 700 /opt/harness-agent/secrets
ln -sfn /opt/harness-agent/releases/v0.4.2 /opt/harness-agent/current
echo "v0.4.2" > /opt/harness-agent/VERSION
```

Upload 8 binaries từ `fxz-harness/dist/linux-amd64/` vào `/opt/harness-agent/releases/v0.4.2/bin/` và chạy `chmod +x /opt/harness-agent/releases/v0.4.2/bin/*`.

### 3.2 Đăng nhập GitHub CLI & Tailscale trên VPS

```bash
# Trên VPS (nếu dùng PR Watcher)
gh auth login   # Chọn HTTPS + Login with a web browser (1 lần duy nhất)

# Kiểm tra IP Tailscale để bind Link Portal an toàn
tailscale ip -4
```

### 3.3 Tạo `/opt/harness-agent/config/harness.env` (`chmod 600`)

Chỉ điền những biến bạn sử dụng. Không bao giờ commit file này lên Git!

```dotenv
# === BẮT BUỘC ===
DISCORD_BOT_TOKEN=<REPLACE_DISCORD_BOT_TOKEN>
LLM_BASE_URL=http://127.0.0.1:20128/v1
LLM_API_KEY=<REPLACE_9ROUTER_LOCAL_API_KEY>
LLM_MODEL_FAST=<REPLACE_MODEL_ID_IN_9ROUTER>

# === BẢO MẬT VAULT & LINK PORTAL (TỰ SINH CHUỖI NGẪU NHIÊN >= 32 KÝ TỰ) ===
FXZ_VAULT_DIR=/opt/harness-agent/secrets
FXZ_VAULT_API_URL=http://127.0.0.1:8090
VAULT_INTERNAL_TOKEN=<openssl rand -hex 32>
VAULT_RESET_KEY=<openssl rand -hex 16>
# Chỉ mở Link Portal trên Tailscale IP (không mở 0.0.0.0 ra internet công cộng!)
LINK_PORTAL_LISTEN_ADDR=<YOUR_TAILSCALE_IP>:8091
LINK_PORTAL_PUBLIC_URL=http://<YOUR_TAILSCALE_IP>:8091

# === KÊNH DISCORD (SẼ ĐƯỢC SCRIPT Ở PHASE 4 IN RA) ===
DISCORD_NOTIFY_CHANNEL_ID=<CHANNEL_REIVEW_PR_ID>
DISCORD_ANNOUNCE_CHANNEL_ID=<CHANNEL_THONG_BAO_ID>
DISCORD_BOOT_CHANNEL_ID=<CHANNEL_KHOI_DONG_VPS_ID>
DISCORD_WAVELINK_CHANNEL_ID=<CHANNEL_WAVELINK_ID>

# === TÙY CHỌN: WEBHOOK PR / GITLAB ===
GITHUB_WEBHOOK_SECRET=<openssl rand -hex 24>
GITLAB_WEBHOOK_TOKEN=

# === TÙY CHỌN: JIRA & LARK ===
JIRA_BASE_URL=
JIRA_EMAIL=
JIRA_API_TOKEN=
LARK_APP_ID=
LARK_APP_SECRET=
LARK_WIKI_NODE_TOKEN=
LARK_TABLE_ID=

# === TÙY CHỌN: HỆ SINH THÁI (WAVELINK / MEMOSTACK / YOUTUBE / NODEPILOT) ===
NINEROUTER_BASE_URL=http://127.0.0.1:20128
NINEROUTER_ENV_FILE=/opt/harness-agent/config/9router.env
MEMOSTACK_BASE_URL=
MEMOSTACK_ENV_FILE=
WAVELINK_BASE_URL=
YOUTUBE_CLIENT_ID=
YOUTUBE_CLIENT_SECRET=
```

### 3.4 Cài `systemd` Services (Boot-First Priority)

Tham khảo mẫu unit chuẩn trong [deploy/systemd/](../deploy/systemd/) và tài liệu [13-vps-bootstrap-and-operations.md](./13-vps-bootstrap-and-operations.md). Đảm bảo sửa `User=` / `Group=` theo user thực tế trên VPS của người dùng (không fix cứng tên user khác).

---

## Phase 4 — Thiết lập Discord Bot & Tự tạo 10 Kênh theo 4 Nhóm

### 4.1 Tạo Bot trên Discord Developer Portal

1. Vào [Discord Developer Portal](https://discord.com/developers/applications) -> **New Application** -> **Bot**.
2. Bật **Privileged Gateway Intents**:
   - **Message Content Intent**: BẬT (bắt buộc để đọc chat & chạy lệnh).
   - **Server Members Intent**: bật nếu cần kiểm tra member.
3. Mời Bot vào Discord Server (`OAuth2 -> URL Generator`):
   - **Scopes:** `bot`, `applications.commands`
   - **Bot Permissions:** `Manage Channels`, `Manage Messages`, `View Channels`, `Send Messages`, `Read Message History`, `Embed Links`, `Use Application Commands`.

### 4.2 Chạy script tạo tự động 4 Nhóm & 10 Kênh + sinh `discord-policy.json`

Trên máy dev hoặc VPS (chỉ cần Python 3.9+, không cần thư viện ngoài):

```bash
export DISCORD_BOT_TOKEN="<TOKEN_BOT_CUA_BAN>"
python3 scripts/setup-discord-channels.py \
  --guild-id "<YOUR_DISCORD_GUILD_ID>" \
  --out-policy /opt/harness-agent/config/discord-policy.json
```

Script hoàn toàn idempotent:
- Kiểm tra danh sách category & kênh hiện có trong Guild.
- Tạo 4 category (`TRUNG TÂM ĐIỀU HÀNH`, `BÁO CÁO & CÔNG VIỆC`, `HẠ TẦNG & KHỞI ĐỘNG VPS`, `HỆ SINH THÁI DỰ ÁN`) và 10 kênh chuyên biệt nếu chưa tồn tại.
- Xuất sẵn `discord-policy.json` phân quyền đầy đủ 53 lệnh và in ra 4 dòng `DISCORD_*_CHANNEL_ID` để Agent điền thẳng vào `harness.env`.

---

## Phase 5 — Cá nhân hóa Workspace & Kết nối Tích hợp

1. Copy các file từ `fxz-harness/picoclaw-workspace/` sang `/opt/harness-agent/data/picoclaw-workspace/`:
   - Sửa `IDENTITY.md` với tên chủ sở hữu, Discord User ID, GitHub handle, tên server, và danh sách module mà người dùng bật ở Phase 0.
   - Sửa `SOUL.md` / `AGENTS.md` (nếu đổi tên thành phố thời tiết mặc định hoặc danh sách kênh/tích hợp).
   - **Lưu ý nâng cấp về sau:** Khi nâng cấp version, **KHÔNG BAO GIỜ** ghi đè `/opt/harness-agent/data/picoclaw-workspace/memory/MEMORY.md` để tránh mất trí nhớ tự học của người dùng.
2. Copy và điền `configs/picoclaw/config.example.json` thành `/opt/harness-agent/config/picoclaw-config.json` (điền `allow_from`, `discord.token`, đường dẫn binary MCP tại `/opt/harness-agent/current/bin/mcp-*` và đường dẫn DB `/opt/harness-agent/data/harness.db`).
3. Khởi động services (`9router` -> `webhook-bridge` -> `picoclaw`).
4. Hướng dẫn người dùng kết nối các tích hợp trực tiếp từ Discord (không đụng code):
   - `/set-weather locations:"Hà Nội, TP.HCM"` (thiết lập khu vực thời tiết mặc định)
   - `/np-set-pin` -> đặt Root PIN 6 số qua popup ẩn để bảo vệ các lệnh điều khiển VPS
   - `/watch-repo repo:<owner/repo>` -> bắt đầu theo dõi PR & commit mới ở `#reivew-pr` (chỉ thông báo, không tốn token review)
   - `/yt-connect`, `/wl-connect`, `/memo-connect` -> kết nối YouTube OAuth, WaveLink, MemoStack qua popup ẩn / Tailscale Link Portal.

---

## Phase 6 — Kiểm tra Sống & Phát hành Phiên bản

Chạy checklist xác minh trên VPS:

```bash
systemctl is-active 9router webhook-bridge picoclaw
/opt/harness-agent/current/bin/webhook-bridge --version
curl -fsS http://127.0.0.1:8090/healthz
curl -fsS http://<YOUR_TAILSCALE_IP>:8091/healthz
journalctl -u picoclaw -n 30 --no-pager   # Đảm bảo log báo Registered 53 guild slash commands
```

Trên Discord:
- Gõ `/fxz` trong `#lệnh` để kiểm tra danh sách lệnh theo 4 nhóm kênh.
- Gõ `/check-server` trong `#check-server` và `/quota` trong `#thong-bao`.
- Chạy `webhook-bridge --announce-release v0.4.2 --notes-file release.md` để đẩy thông báo phát hành đầu tiên lên `#thong-bao`.
