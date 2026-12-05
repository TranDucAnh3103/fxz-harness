# 11. Kế hoạch Phương án 1: Bootstrap Wizard & Control CLI qua CMD (`fxz.cmd`)

> **Trạng thái:** Bản kế hoạch kiến trúc đã chốt thông số (Chưa viết code — chờ duyệt để triển khai).  
> **Upstream đã fork:** [fork-persional/9router-go](https://github.com/fork-persional/9router-go) (Go, ~42 MB RAM, CGO-free, no-AVX) & [fork-persional/picoclaw](https://github.com/fork-persional/picoclaw) (Go Agent + Discord Bot + ReAct).

---

## 1. Nguyên tắc cốt lõi đã thống nhất

1. **Mặc định TẮT toàn bộ MCP & Webhook:**
   * Sau `fxz init` hoặc deploy mới, cả 3 MCP (`jira`, `lark`, `git-sys`) đều ở trạng thái **`enabled: false`** và `webhook-bridge.service` ở trạng thái **`disabled`**.
   * Hệ thống lõi khởi động chỉ chạy **`9router-go`** (~42 MiB) + **`picoclaw`** (~15–20 MiB) để duy trì Discord Bot + 9Router ở mức RAM siêu nhẹ (~60 MiB).
2. **Chạy tối đa 1–2 MCP cùng lúc (Chống tràn RAM):**
   * **Lớp 1 (Cấp CLI & Config):** `fxz enable` giới hạn tối đa **2 MCP** được bật đồng thời (`MAX_ACTIVE_MCPS=2`, mặc định khuyến nghị bật 1–2 con đúng nhu cầu). Khi đã đủ 2 MCP đang bật mà cần bật con thứ 3, CLI yêu cầu tắt bớt hoặc dùng `fxz switch <mcp1> [mcp2]` để hoán đổi nhanh.
   * **Lớp 2 (Nâng cấp Runtime trong `fork-persional/picoclaw`):** Bổ sung chế độ **LRU Pool (`max_active_mcp = 2`, `idle_timeout = 300s`)** thay cho cơ chế spawn đồng loạt tất cả server `enabled: true` lúc boot, đảm bảo tại mọi thời điểm chỉ tối đa 1–2 tiến trình MCP sống trên RAM.
3. **Hợp nhất 100% dữ liệu trên Server vào `/opt/harness-agent/`:**
   * Mọi binary, config, secret, dữ liệu runtime (SQLite, `9router-go` `DATA_DIR`, `picoclaw-workspace`) và backup của tất cả service (`9router-go`, `picoclaw`, `webhook-bridge`, `mcp-*`) đều nằm gọn dưới `/opt/harness-agent/...`.

---

## 2. Cấu trúc thư mục hợp nhất trên Local & Homeserver

### 2.1. Trên máy Windows Dev (`f:\Build\Harness-agent\`)
```text
f:\Build\Harness-agent\
├── fxz-harness\                     # Repo chính (TranDucAnh3103/fxz-harness)
│   ├── fxz.cmd                      # Entrypoint gọi từ CMD/PowerShell
│   ├── scripts\fxz.ps1              # Wizard, enable/disable, build, deploy & control
│   ├── deploy\scripts\install-homeserver.sh
│   └── .local-deploy\               # [GITIGNORED + HUSKY BLOCKED] Config/Secret cục bộ
│       ├── 9router.env
│       ├── harness.env
│       └── picoclaw-config.json
├── picoclaw\                        # Fork: fork-persional/picoclaw
└── 9router-go\                      # Fork: fork-persional/9router-go
```

### 2.2. Trên `homeserver310306` (`/opt/harness-agent/` duy nhất)
```text
/opt/harness-agent/
├── current -> /opt/harness-agent/releases/<version>
├── releases/
│   └── <version>/
│       └── bin/
│           ├── 9router-go           # Go LLM Router (:20128)
│           ├── picoclaw             # Discord Bot + ReAct + Cron (:18790)
│           ├── webhook-bridge       # PR Webhook HTTP Receiver (:8090, mặc định tắt)
│           ├── mcp-jira             # MCP Server (mặc định tắt)
│           ├── mcp-lark             # MCP Server (mặc định tắt)
│           └── mcp-git-sys          # MCP Server (mặc định tắt)
├── config/                          # chmod 700; các file bên trong chmod 600
│   ├── 9router.env
│   ├── harness.env
│   └── picoclaw-config.json
├── data/                            # ReadWritePaths của systemd
│   ├── 9router/                     # DATA_DIR cho 9router-go
│   ├── picoclaw-workspace/          # AGENTS.md, HEARTBEAT.md
│   ├── webhook-bridge.db            # SQLite WAL cho webhook-bridge
│   └── backups/                     # Backup định kỳ
└── logs/                            # Log phụ (chính vẫn dùng journalctl)
```

---

## 3. Danh sách lệnh CMD (`fxz <command>`)

### Nhóm A: Quét, Clone & Cấu hình tối thiểu ban đầu
| Lệnh | Hành vi tự động |
| :--- | :--- |
| **`fxz doctor`** | Kiểm tra `git`, `go`, `gh`, `ssh`/`scp`, `bun` (tùy chọn); kiểm tra `homeserver` qua Tailscale (`100.123.94.61`), RAM/Disk trống và các cổng `20128`, `18790`, `8090`. |
| **`fxz clone`** | Quét `..\picoclaw` (`fork-persional/picoclaw`) và `..\9router-go` (`fork-persional/9router-go`). Thiếu repo nào tự clone + gắn remote `upstream`; có rồi thì `fetch`. |
| **`fxz init`** | **Wizard tối giản (chỉ hỏi phần lõi):**<br>1. `9router-go`: Port (`20128`), `INITIAL_PASSWORD` & `JWT_SECRET` (Enter = tự sinh ngẫu nhiên).<br>2. `picoclaw` Discord: `DISCORD_BOT_TOKEN`, `DISCORD_USER_ID` (`allow_from`).<br>3. Ghi `.local-deploy/` với **tất cả MCP & Webhook mặc định `enabled: false`**. |

### Nhóm B: Bật / Tắt & Điền thông tin từng MCP / Webhook (Quản lý RAM 1–2 MCP)
| Lệnh | Hành vi tự động |
| :--- | :--- |
| **`fxz list`** | Liệt kê trạng thái hiện tại của `jira`, `lark`, `git-sys`, `webhook` (`ENABLED`/`DISABLED`, đã đủ credentials hay chưa, tổng số MCP đang bật `X/2`). |
| **`fxz enable <target>`** | `<target>` thuộc `{jira, lark, git-sys, webhook}`:<br>• Nếu là MCP và đã có `>= 2` MCP đang bật -> chặn/hỏi tắt bớt 1 con (hoặc gợi ý dùng `fxz switch`).<br>• Kiểm tra credentials của `<target>` trong `.local-deploy/`: nếu chưa có hoặc truyền `--reconfigure`, tự động hỏi điền từng trường cần thiết (`JIRA_*`, `LARK_*`, `GITHUB_*`...).<br>• Bật `enabled: true` trong `picoclaw-config.json` (hoặc enable `webhook-bridge.service`), đồng bộ lên `/opt/harness-agent/config/` và restart service tương ứng. |
| **`fxz disable <target>`** | Đặt `enabled: false` cho MCP (hoặc stop + disable `webhook-bridge.service`), đồng bộ lên server và giải phóng RAM ngay lập tức. |
| **`fxz switch <m1> [m2]`** | Lệnh tiện lợi: tắt toàn bộ MCP khác, chỉ bật đúng 1 hoặc 2 MCP chỉ định (`m1`, `m2`), hỏi bổ sung credentials nếu thiếu rồi apply lên server. |
| **`fxz config <target>`** | Chỉ sửa lại credentials của `9router`, `discord`, `jira`, `lark`, `git-sys`, hoặc `webhook` mà không đụng phần khác. |

### Nhóm C: Build, Triển khai & Điều khiển vận hành
| Lệnh | Hành vi tự động |
| :--- | :--- |
| **`fxz build`** | Cross-compile `GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=0`: `mcp-jira`, `mcp-lark`, `mcp-git-sys`, `webhook-bridge`, `picoclaw` (từ `..\picoclaw`), và `9router-go` (từ `..\9router-go` nếu có `bun`, hoặc fallback tải binary `noavx` từ release `luqman-v1/9router-go` / `fork-persional/9router-go`). |
| **`fxz deploy`** | Chạy `install-homeserver.sh` tạo cấu trúc `/opt/harness-agent/...`, đẩy 6 binaries + `picoclaw-workspace` + `systemd` units, kiểm tra SHA256, swap symlink `/opt/harness-agent/current`, khởi động `9router` + `picoclaw` (và chỉ khởi động `webhook-bridge` nếu đã bật qua `fxz enable webhook`). Tự rollback nếu healthcheck thất bại. |
| **`fxz status`** | Xem trạng thái `systemd` của `9router`, `picoclaw`, `webhook-bridge`, số MCP đang bật (`X/2`), RSS RAM từng tiến trình, RAM/Swap tổng của server. |
| **`fxz logs <svc> [-f]`** | Tail `journalctl` (`9router`, `picoclaw`, `webhook`, `all`). |
| **`fxz restart <svc>`** | Restart nhanh service chỉ định. |
| **`fxz dashboard`** | Mở SSH tunnel `127.0.0.1:20128 -> homeserver:20128` và mở UI `9router-go` trên trình duyệt. |
| **`fxz set-router-key`** | Hỏi API key tạo từ UI `9router-go`, cập nhật vào `.local-deploy/` + `/opt/harness-agent/config/`, restart `picoclaw` (và `webhook-bridge` nếu đang bật). |
| **`fxz tunnels`** | Chạy `ssh homeserver "~/get-tunnels.sh"` xem các URL Cloudflare Tunnel. |
| **`fxz backup`** | Chạy online backup `/opt/harness-agent/data/` vào `/opt/harness-agent/data/backups/` (giữ 7 bản gần nhất). |

---

## 4. Các file kiến trúc liên quan cần cập nhật đồng bộ trước khi code

* [01-tech-stack-and-dependencies.md](./01-tech-stack-and-dependencies.md) — Cập nhật ngân sách RAM với `9router-go` (~42 MiB) + `picoclaw` (~15–20 MiB) + tối đa 1–2 MCP cùng lúc.
* [05-mcp-servers-specification.md](./05-mcp-servers-specification.md) — Cập nhật chính sách mặc định tắt, giới hạn tối đa 1–2 MCP đồng thời và cơ chế LRU Idle-Reap Pool.
* [08-homeserver-deployment-and-networking.md](./08-homeserver-deployment-and-networking.md) — Hợp nhất toàn bộ thư mục `/opt/harness-agent/...` và bảng cổng (`20128`, `18790`, `8090`).
* [AGENTS.md](../AGENTS.md) & [README.md](../README.md) — Đồng bộ đường dẫn `/opt/harness-agent/...` và quy tắc tối đa 1–2 MCP.
