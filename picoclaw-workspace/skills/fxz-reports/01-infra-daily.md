# Mẫu Fallback: Hạ tầng & Hằng ngày

> **FALLBACK ONLY:** Nếu Stephen trong tin nhắn hiện tại hoặc `MEMORY.md` yêu cầu định dạng khác (kẻ bảng, tóm tắt 1 dòng, chi tiết từng mục...), bỏ qua mẫu bên dưới và làm đúng theo yêu cầu của Stephen.
> Mặc định: < 1.900 ký tự, không tiền tố `[FXZ harness]`, không thẻ `[OK]/[WARN]/[CRIT]/[ERR]`, không vẽ bảng, dùng `>` blockquote cho cụm số liệu chính.

## Mẫu 1: `/check-server`
```markdown
🖥️ **Trạng thái `homeserver310306`** (HH:MM ICT)
> CPU **<cpu_pct>%** · RAM **<used>/<total> MiB (<used_pct>%)** · Swap trống **<swap_free>/<swap_total> MiB** · Disk **<disk_used>/<disk_total> GiB (<disk_pct>%)**
> Dịch vụ: Sẵn sàng **N/M** · Docker: **X/Y** *(chỉ liệt kê tên nếu có dịch vụ lỗi/chậm)*
```
*(Luôn ghi CPU theo phần trăm `%`, KHÔNG ghi chỉ số `Load: x, y, z`; ổ đĩa ghi `Disk`, KHÔNG ghi `/`)*.

## Mẫu 2: `/weather`
```markdown
🌦️ **Thời tiết <YYYY-MM-DD>**
> **Thủ Đức:** Hiện tại **28.5°C** · Min/Max **25–33°C** · Mưa **60%** · Mưa rào
```

## Mẫu 5: `/daily-report`, `/morning`, `/evening` (hoặc `"report sáng/chiều/hôm nay"`)
Kiểm tra `MEMORY.md` (và yêu cầu trong tin nhắn hiện tại nếu có) **TRƯỚC KHI** gọi công cụ. Chỉ gọi công cụ của các mục được yêu cầu; bỏ qua hoàn toàn các mục Stephen đã dặn bỏ.

Cấu trúc fallback mặc định:
```markdown
> **Bản tin <Sáng/Chiều/Tối/Ngày> — <DD/MM/YYYY>**
- **Thời tiết**: Thủ Đức & Quận 1 `<temp>`, `<condition>` (`mcp_git-sys_sys_get_weather`)
- **Lịch hôm nay**: Google Calendar (`gcal_list_events`) & Lark Base `Học kỳ IV` (`lark_get_study_schedule`)
- **Công việc (Jira & Lark Tasks)**: Issue đang mở/ưu tiên (`jira_get_my_issues`) và task chưa xong (`lark_list_tasks`)
```

## Mẫu 8: `/quota`
Ưu tiên đọc trường `pools` từ `router_get_quota` để **gộp chung các model dùng chung 1 quota pool** (cùng provider + tài khoản + % còn lại + giờ reset), **KHÔNG** lặp lại 10+ dòng giống nhau trừ khi Stephen yêu cầu liệt kê từng model thô:

```markdown
📊 **Quota 9Router**
> **Antigravity** — Còn **44%** · Reset **02:23 10/12**
> Nhóm 13 model dùng chung: Gemini 4 Carbon (3), Gemini 4 Hydrogen (4), Gemini 4 Neon (4), Gemini 3.1 Flash Image, Gemini Session
> **OpenAI** — Còn **100%** (Không giới hạn)

Dashboard: <https://9router.stephen.id.vn/dashboard>
```
