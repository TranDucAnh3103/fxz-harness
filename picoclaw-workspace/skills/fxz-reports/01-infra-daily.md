# Mẫu Fallback Mobile-First: Hạ tầng & Hằng ngày

> **FALLBACK ONLY:** Nếu Stephen trong tin nhắn hiện tại (Ưu tiên 1) hoặc `MEMORY.md` (Ưu tiên 2) yêu cầu định dạng khác, bỏ qua mẫu bên dưới và làm đúng theo yêu cầu đó.
> Trình bày thoáng trên mobile: tiêu đề `###`, tách nhóm bằng dòng trống, số liệu chính in đậm, metadata phụ dùng `-#`, KHÔNG dồn hàng chục dòng vào `>`.

## Mẫu 1: `/check-server`
```markdown
### 🖥️ Trạng thái `homeserver310306`

- **CPU:** **<cpu_pct>%**
- **RAM:** **<used> / <total> MiB (<used_pct>%)** *(Swap trống `<swap_free>/<swap_total>` MiB)*
- **Disk:** **<disk_used> / <disk_total> GiB (<disk_pct>%)**
- **Hệ thống:** **N/M** dịch vụ · **X/Y** Docker *(chỉ liệt kê tên nếu có mục lỗi)*

-# Cập nhật lúc HH:MM ICT
```
*(Luôn ghi CPU theo `%`, KHÔNG ghi `Load: x, y, z`; ổ đĩa ghi `Disk`, KHÔNG ghi `/`)*.

## Mẫu 2: `/weather`
```markdown
### 🌦️ Thời tiết <YYYY-MM-DD>

**Thủ Đức:** **28.5°C** · Mưa rào
-# Min/Max 25–33°C · Khả năng mưa 60%
```

## Mẫu 5: `/daily-report`, `/morning`, `/evening` (hoặc `"report sáng/chiều/hôm nay"`)
Kiểm tra `MEMORY.md` và tin nhắn hiện tại TRƯỚC KHI gọi công cụ. Chỉ gọi công cụ của các mục được phép; bỏ qua hoàn toàn mục đã dặn bỏ (ví dụ server/VPS, WaveLink, MemoStack...).

```markdown
### ☀️ Bản tin <Sáng/Chiều/Tối> · <DD/MM/YYYY>

**Thời tiết**
- Thủ Đức & Quận 1: `<temp>`, `<condition>` (`mcp_git-sys_sys_get_weather`)

**Lịch hôm nay**
- Google Calendar (`gcal_list_events`) & Lark Base (`lark_get_study_schedule`)

**Công việc**
- Jira (`jira_get_my_issues`) & Lark Tasks (`lark_list_tasks`)
```

## Mẫu 8: `/quota`
Dùng trường `by_account` (và `summary`) từ `router_get_quota` để hiển thị **theo từng tài khoản (rút gọn tên trước `@`)**, chia rõ 2 nhóm **Cần chú ý** (`red`/`yellow`) và **Ổn định** (`ok`):
- Nhóm **Cần chú ý**: hiển thị đầy đủ % pool chính + giờ reset ICT + 1 dòng phụ `-#` cho pool phụ & nhóm model.
- Nhóm **Ổn định**: mỗi tài khoản chỉ 1 dòng ngắn gọn *(ghi thêm pool phụ nếu < 100%)*.
- **KHÔNG** lặp lại tiền tố `Antigravity (email@gmail.com) - ...` 10 lần và **KHÔNG** bọc trong khối `>`.

```markdown
### 📊 Quota 9Router · <total_accounts> tài khoản

🔴 **Cần chú ý (<low_accounts>)**
**stevejohn0174** — **13%** · 13 model chính · reset `11:07 13/12`
-# Session 98% · Gemini 4 (Hydrogen, Neon, Carbon), Flash Image

**lamphong6769** — **16%** · 13 model chính · reset `02:23 10/12`
-# Weekly 27% · Gemini 4 (Hydrogen, Neon, Carbon), Flash Image

🟢 **Ổn định (<ok_accounts>)**
- **piganh408** — **95%** *(Weekly 61%)*
- **downgame938r3** — **100%** *(Claude 65% · Weekly 74%)*
- **stevejobvietnam321** — **100%** *(Weekly 99%)*

-# [Mở Dashboard 9Router](<https://9router.stephen.id.vn>)
```
