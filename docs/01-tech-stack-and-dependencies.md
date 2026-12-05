# 01. Công nghệ sử dụng, Thư viện & Ngân sách bộ nhớ

Tài liệu này chốt toàn bộ ngăn xếp công nghệ (tech stack), phiên bản toolchain, các thư viện Go được phép sử dụng và cơ sở kỹ thuật đằng sau từng lựa chọn để đảm bảo tuân thủ nghiêm ngặt giới hạn phần cứng của `homeserver310306`.

---

## 1. Ràng buộc nền tảng từ phần cứng đích

Dựa trên thông số thực tế của `homeserver310306` (Acer Aspire 5733Z):
* **CPU:** Intel Pentium P6200 (2 Cores / 2 Threads @ 2.13 GHz, kiến trúc Arrandale x86_64).
  * **Điểm chí mạng:** CPU này **không hỗ trợ tập lệnh AVX** (cũng không có SSE4.1/SSE4.2).
  * **Hệ quả build bắt buộc:** Mọi binary Go biên dịch cho production **phải** đặt biến môi trường `GOAMD64=v1` (baseline x86-64/SSE2). Nếu dùng `GOAMD64=v2` trở lên hoặc thư viện C/Rust biên dịch mặc định `-march=native` trên máy CI hiện đại, tiến trình trên server sẽ crash ngay lập tức với lỗi `SIGILL (Illegal instruction)`.
* **RAM vật lý:** ~3.51 GiB (đã dùng ~1.2 GiB cho WaveLink + MemoStack + NodePilot, khả dụng ~2.3 GiB).
  * **Ngân sách mục tiêu cho toàn bộ cụm Agent:** `< 100 MiB` RSS tổng cho 1 tiến trình chính `harness-agent` và 3 tiến trình con MCP (`mcp-jira`, `mcp-lark`, `mcp-git-sys`).
* **Không dùng Docker cho lớp Agent:** Giảm overhead của `containerd`/overlayfs/bridge network, chạy trực tiếp static binary dưới `systemd`.

---

## 2. Go Toolchain & Cấu hình biên dịch

| Thành phần | Lựa chọn | Lý do kỹ thuật |
| :--- | :--- | :--- |
| **Go Version** | **Go 1.24.x** (tối thiểu 1.23+) | Hỗ trợ enhanced routing trên `net/http` (`POST /webhooks/github`), `log/slog`, tối ưu footprint GC & `GOMEMLIMIT`, chuẩn hóa `os.Root` và `testing` mới. |
| **CGO** | `CGO_ENABLED=0` | Tạo **static binary** 100%, không phụ thuộc `glibc` phiên bản giữa máy Windows/GitHub Runner và Ubuntu 24.04.5 LTS. Cross-compile từ Windows hoặc Linux CI chỉ cần 1 lệnh. |
| **Microarchitecture** | `GOAMD64=v1` | Đảm bảo tương thích tuyệt đối với Intel Pentium P6200 (không phát sinh lệnh POPCNT/SSE4.2/AVX). |
| **Linker Flags** | `-ldflags="-s -w"` | Strip symbol table và DWARF debug info giúp giảm kích thước mỗi binary từ ~20-25 MB xuống ~10-14 MB (tiết kiệm RAM page-cache khi load binary). |
| **Runtime GC Tuning** | `GOMEMLIMIT=70MiB`, `GOGC=50` | Đặt soft memory limit cho Go runtime để GC thu hồi bộ nhớ tích cực hơn trước khi chạm ngưỡng trần 100 MiB của cả cụm. |

---

## 3. Ma trận lựa chọn thư viện Go (Dependency Stack)

Nguyên tắc chọn thư viện: **Ưu tiên Standard Library (`stdlib`)**, chỉ thêm thư viện ngoài khi giải quyết đúng giao thức phức tạp (Discord WebSocket, MCP JSON-RPC, SQLite, Cron), tránh các framework "all-in-one" nặng nề (như Gin, Fiber, GORM, Viper bản full kéo theo hàng chục dependencies).

| Lớp chức năng | Thư viện đề xuất | Thư viện bị loại & Lý do | Ghi chú triển khai |
| :--- | :--- | :--- | :--- |
| **Discord Bot** | `github.com/bwmarrin/discordgo` | `disgord` (nặng hơn, cộng đồng nhỏ hơn) | Rất nhẹ (~8–12 MiB RAM khi giữ 1 Gateway WS), hỗ trợ đầy đủ Slash Commands, Embeds, Threads và Reconnect tự động. |
| **SQLite Driver** | `modernc.org/sqlite` (Pure Go) | `mattn/go-sqlite3` (cần CGO, phức tạp cross-compile từ Windows & rủi ro tập lệnh C trên P6200) | Không cần CGO, giữ `CGO_ENABLED=0`. Cấu hình `cache_size=-4000` (4 MiB) và `mmap_size=0` để kiểm soát chặt RSS. |
| **MCP SDK** | `github.com/modelcontextprotocol/go-sdk` *(hoặc `github.com/mark3labs/mcp-go`)* | Tự viết JSON-RPC 2.0 thủ công (dễ sai spec `initialize` / `tools/list` / `notifications`) | Đọc/ghi JSON-RPC 2.0 qua `os.Stdin` / `os.Stdout`. Chốt 1 SDK duy nhất cho cả MCP Client (trong `harness-agent`) và 3 MCP Server. |
| **HTTP Server & Webhook** | `net/http` (**Stdlib**) | `gin-gonic/gin`, `gofiber/fiber`, `labstack/echo` (không cần thiết cho 3–4 endpoints) | Từ Go 1.22+, `http.ServeMux` hỗ trợ `POST /webhooks/{provider}` và path params gốc, zero overhead. |
| **HTTP Client (9Router / API)** | `net/http` (**Stdlib**) + `crypto/hmac` | `resty`, `go-openai` (có thể viết client OpenAI-compatible ~150 dòng để kiểm soát chặt timeout, streaming & circuit breaker) | Dùng `http.Client` với `Transport` giới hạn `MaxIdleConnsPerHost`, `IdleConnTimeout` và `context.WithTimeout` rõ ràng. |
| **Cron Scheduler** | `github.com/robfig/cron/v3` | `gocron` (nhiều dependency phụ) | Chuẩn công nghiệp, hỗ trợ `cron.WithLocation(loc)` cho múi giờ `Asia/Ho_Chi_Minh` và `cron.Recover` chống panic. |
| **Structured Logging** | `log/slog` (**Stdlib**) | `uber-go/zap`, `rs/zerolog` (không cần zero-alloc cực đoan cho traffic cá nhân) | Output dạng JSON ra `stdout`/`stderr`, để `systemd-journald` tự động thu thập, xoay vòng log và truy vấn qua `journalctl`. |
| **Config & YAML** | `gopkg.in/yaml.v3` + `os.Getenv` | `spf13/viper` (kéo theo hàng loạt module nặng như `fsnotify`, `mapstructure`, `cobra`) | Parse 1 file `config.yaml` sạch sẽ kết hợp override từ biến môi trường (`secrets.env`). |
| **System Vitals (`mcp-git-sys`)** | `github.com/shirou/gopsutil/v4` *(chỉ các subpackage `cpu`, `mem`, `disk`, `host`)* hoặc đọc trực tiếp `/proc/*` | Import toàn bộ suite giám sát nặng | Đọc `/proc/meminfo`, `/proc/loadavg` hoặc `gopsutil/v4` cho kết quả tức thì (< 1ms) với footprint cực nhỏ. |
| **Testing & Assertions** | `testing` (**Stdlib**) + `net/http/httptest` + `github.com/stretchr/testify` *(tùy chọn)* | Mock frameworks sinh code phức tạp | Dùng interface nhỏ + `httptest.Server` + Golden JSON files cho test pre-filtering. |

> [!TIP]
> **Ghi chú về MCP SDK:** Trước khi `go get`, kiểm tra API ổn định mới nhất giữa `github.com/modelcontextprotocol/go-sdk` (SDK chính thức) và `github.com/mark3labs/mcp-go`. Cả hai đều nhẹ; nếu chọn `modelcontextprotocol/go-sdk`, ưu điểm là bám sát đặc tả MCP mới nhất; nếu cần API cực gọn cho stdio server/client, `mark3labs/mcp-go` cũng rất phổ biến. Quan trọng là bọc sau một `internal/mcpclient` interface nội bộ để dễ thay đổi nếu cần.

---

## 4. Phân bổ ngân sách bộ nhớ (Hybrid Stack: `9router-go` + `picoclaw` + 1–2 MCP)

Để toàn bộ hệ thống chạy ổn định 24/7 trên máy 3.51 GiB RAM (đang chạy song song MySQL, MongoDB 4.4, WaveLink, MemoStack, NodePilot) mà không kích hoạt Swap thrashing, các thành phần được kiểm soát như sau:

| Tiến trình | Nguồn / Vai trò | Trạng thái mặc định | Mục tiêu RSS | Giới hạn `systemd` (`MemoryMax`) |
| :--- | :--- | :--- | :--- | :--- |
| `9router-go` | `fork-persional/9router-go` (LLM Gateway `:20128`) | **Bật** | `40 – 55 MiB` | `100 MiB` (`GOMEMLIMIT=60MiB`) |
| `picoclaw` | `fork-persional/picoclaw` (Discord Bot + ReAct + Cron) | **Bật** | `15 – 25 MiB` | `90 MiB` (`GOMEMLIMIT=40MiB`) |
| `mcp-*` (tối đa 1–2 con) | Child process `stdio` (`mcp-jira`, `mcp-lark`, `mcp-git-sys`) | **Tắt hết mặc định** | `10 – 25 MiB` (1–2 con) | Nằm trong cgroup của `picoclaw` |
| `webhook-bridge` | `fxz-harness` (GitHub/GitLab Webhook `:8090` + SQLite) | **Tắt mặc định** | `12 – 18 MiB` (khi bật) | `40 MiB` (`GOMEMLIMIT=20MiB`) |
| **Tổng thực tế** | **Mặc định (Core) / Khi bật 1–2 MCP + Webhook** | — | **`~60 – 80 MiB` / `~85 – 120 MiB`** | Tối đa không vượt quá `230 MiB` |

### Chiến lược kiểm soát RAM tối đa
1. **Tắt mặc định & Chỉ bật 1–2 MCP cùng lúc:** Không bao giờ chạy đồng loạt cả 3 MCP + Webhook nếu chưa cần dùng; quản lý bật/tắt tức thì qua `fxz enable` / `fxz disable` / `fxz switch`.
2. **Pre-filtering ngay khi parse HTTP Response trong MCP:** Định nghĩa Go `struct` chỉ chứa đúng các trường cần thiết (`Key`, `Summary`, `Status.Name`, `Updated`). `encoding/json` bỏ qua toàn bộ trường rác mà không cấp phát bộ nhớ.
3. **Tắt `mmap` của SQLite (`mmap_size=0`):** `cache_size=-4000` (4 MiB) và `temp_store=FILE` trong `webhook-bridge`.
4. **Hỗ trợ LRU / Idle-Reap Pool trong `fork-persional/picoclaw`:** Đóng tiến trình MCP con sau 5 phút nhàn rỗi và chỉ giữ tối đa 1–2 tiến trình hoạt động song song.

---

## 5. Công nghệ ngoại vi & Hạ tầng (External Services & Infra)

| Thành phần | Công nghệ / Dịch vụ | Vai trò trong kiến trúc |
| :--- | :--- | :--- |
| **LLM Gateway** | **`fork-persional/9router-go`** (`127.0.0.1:20128`) | Self-hosted Go proxy xoay vòng API key, fallback model, RTK token saver (build `GOAMD64=v1`). |
| **Agent & Discord** | **`fork-persional/picoclaw`** (`127.0.0.1:18790`) | Discord Gateway Bot (`allow_from`), ReAct loop, Cron và quản lý MCP tools. |
| **Ingress Công khai** | **Cloudflare Tunnel (`cloudflared`)** | Nhận HTTP Webhook từ GitHub/GitLab vào `127.0.0.1:8090` khi bật `webhook-bridge`. |
| **Quản trị nội bộ** | **Tailscale (`100.123.94.61`)** | SSH, deploy từ Windows (`100.80.113.123`), SSH port-forward vào Dashboard `9router-go` (`:20128`). |
| **Process Manager** | **Ubuntu `systemd` + `journald`** | Quản lý tất cả binary đặt chung dưới `/opt/harness-agent/`, restart & giới hạn cgroup RAM/CPU. |
