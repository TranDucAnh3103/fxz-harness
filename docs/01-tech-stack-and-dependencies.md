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

## 4. Phân bổ ngân sách bộ nhớ (Memory Budget < 100 MiB)

Để toàn bộ hệ thống chạy ổn định 24/7 trên máy 3.51 GiB RAM (đang chạy song song MySQL, MongoDB 4.4, WaveLink, MemoStack, NodePilot) mà không kích hoạt Swap thrashing, ngân sách RSS được phân bổ như sau:

| Tiến trình | Vai trò | Mục tiêu RSS bình thường | Giới hạn trần (`GOMEMLIMIT`) | Ghi chú tối ưu |
| :--- | :--- | :--- | :--- | :--- |
| `harness-agent` | Điều phối trung tâm, Discord WS, Webhook HTTP, Cron, SQLite, ReAct | `30 – 42 MiB` | `55 MiB` | Tắt `mmap` của SQLite (`mmap_size=0`), giới hạn queue webhook & buffer đọc HTTP body `<= 1 MiB`. |
| `mcp-jira` | Child process `stdio`, gọi Jira REST API & lọc JSON | `10 – 14 MiB` | `15 MiB` | Decode JSON kiểu streaming/struct chọn lọc thay vì `map[string]any` toàn bộ response lớn. |
| `mcp-lark` | Child process `stdio`, quản lý `tenant_access_token` & Lark API | `10 – 14 MiB` | `15 MiB` | Chỉ cache token trong RAM và danh sách lịch/task hiện tại ngắn hạn (hoặc không cache). |
| `mcp-git-sys` | Child process `stdio`, lấy PR diff (GitHub/GitLab) & thông số host | `10 – 14 MiB` | `15 MiB` | Cắt bớt diff vượt ngưỡng ngay khi đọc stream từ API, không nạp cả patch khổng lồ vào RAM. |
| **Tổng cộng** | **4 tiến trình chạy đồng thời** | **`~60 – 84 MiB`** | **`100 MiB`** | `systemd` đặt `MemoryHigh=95M`, `MemoryMax=128M` (an toàn). |

### Chiến lược giữ RAM dưới 100 MiB
1. **Không giữ lịch sử hội thoại vô hạn trong RAM:** Mọi lịch sử Discord lưu trong SQLite, mỗi lần gọi LLM chỉ query `N` tin nhắn gần nhất (ví dụ 8–10 lượt).
2. **Pre-filtering ngay khi parse HTTP Response trong MCP:** Định nghĩa Go `struct` chỉ chứa đúng các trường cần thiết (ví dụ `Key`, `Summary`, `Status.Name`, `Priority.Name`, `Updated`). `encoding/json` tự động bỏ qua toàn bộ các trường thừa của Jira/Lark mà không cấp phát bộ nhớ cho chúng.
3. **Giới hạn đồng thời (Concurrency Cap):** Worker pool tối đa 2–3 tác vụ LLM/Webhook chạy song song (phù hợp CPU 2 nhân P6200).
4. **Cân nhắc Lazy Spawn cho MCP Server (tùy chọn nâng cao):**
   * Mặc định chạy 3 MCP server ở chế độ persistent `stdio` (~12 MiB × 3 = ~36 MiB) để phản hồi tức thì `< 10 ms`.
   * Nếu sau này thêm nhiều MCP server mới (ví dụ Notion, Gmail), kiến trúc `mcpclient` hỗ trợ chế độ **idle-reap** (tắt process con sau 10 phút không dùng, tự spawn lại trong ~30 ms khi có tool call).

---

## 5. Công nghệ ngoại vi (External Services & Infra)

| Thành phần | Công nghệ / Dịch vụ | Vai trò trong kiến trúc |
| :--- | :--- | :--- |
| **LLM Gateway** | **9Router** (OpenAI-Compatible `/v1/chat/completions`) | Định tuyến model suy luận ra ngoài (cloud/API), không chạy model AI cục bộ trên Pentium P6200. |
| **Channel tương tác** | **Discord Bot** (Gateway WebSocket + Slash Commands) | Giao diện người-máy duy nhất: nhận lệnh, gửi báo cáo sáng/tối và cảnh báo PR. |
| **Ingress Công khai** | **Cloudflare Tunnel (`cloudflared`)** | Nhận HTTP Webhook từ GitHub/GitLab vào `127.0.0.1:8090` không cần mở port router. |
| **Quản trị nội bộ** | **Tailscale (`100.123.94.61`)** | SSH, deploy từ Windows (`100.80.113.123`), truy cập endpoint `/healthz` và `/metrics` nội bộ. |
| **Process Manager** | **Ubuntu `systemd` + `journald`** | Tự động khởi động cùng server, restart khi lỗi, giới hạn cgroup RAM/CPU và quản lý log. |
