# Mẫu Báo cáo Hạ tầng & Hằng ngày

Mỗi báo cáo < 1.900 ký tự, không emoji Unicode mặc định, liệt kê từng dòng thân thiện mobile (KHÔNG vẽ bảng), nhãn `[OK]`/`[WARN]`/`[CRIT]`/`[ERR]`. Nếu `MEMORY.md` có quy tắc mới hơn từ Stephen thì ưu tiên theo `MEMORY.md`.

## Mẫu 1: `/check-server`
```markdown
**[FXZ harness] Kiểm tra Server `homeserver310306`**
_Thời điểm: HH:MM (ICT)_
- CPU: `<cpu_pct>%` | RAM đang dùng: `<used>/<total> MiB (<used_pct>%)` | Swap trống: `<swap_free>/<swap_total> MiB` | Disk: `<disk_used>/<disk_total> GiB (<disk_pct>%)`
- `[OK]` Active (`N/M`): `<services>` | `[ERR]` *(nếu có)*: `<failed>`
```
*(Luôn ghi CPU theo phần trăm `%`, KHÔNG ghi chỉ số `Load: x, y, z`; ổ đĩa chỉ ghi `Disk`, KHÔNG ghi `/`)*.

## Mẫu 2: `/weather`
```markdown
**[FXZ harness] Thời tiết (<YYYY-MM-DD>)**
- **Thủ Đức**: Hiện tại `28.5 C` | Min/Max `25/33 C` | Mưa `60%` | Mưa rào
```

## Mẫu 5: `/daily-report`, `/morning`, `/evening` (hoặc `"report sáng/chiều/hôm nay"`)
**QUY TẮC ƯU TIÊN TUYỆT ĐỐI:** Luôn kiểm tra mục `Quy tắc bắt buộc của Stephen` trong `MEMORY.md` TRƯỚC KHI gọi công cụ. Chỉ gọi đồng thời các công cụ MCP thuộc những mục Stephen yêu cầu; **tuyệt đối KHÔNG gọi và KHÔNG hiển thị** bất kỳ mục nào Stephen đã dặn bỏ (ví dụ: server/VPS, sức khỏe hạ tầng, Cloudflare Quick Tunnel, WaveLink, MemoStack...). Nếu một nguồn nằm trong phạm vi yêu cầu bị trống/lỗi thì ghi rõ trạng thái của nguồn đó.

Cấu trúc mặc định (chỉ áp dụng cho phần không bị `MEMORY.md` ghi đè):
```markdown
> **Bản tin <Sáng/Chiều/Tối/Ngày> — <DD/MM/YYYY>**
- **Thời tiết**: Thủ Đức & Quận 1 `<temp>`, `<condition>` (`mcp_git-sys_sys_get_weather`)
- **Lịch hôm nay**: Google Calendar (`gcal_list_events`) & Lark Base `Học kỳ IV` (`lark_get_study_schedule`)
- **Công việc (Jira & Lark Tasks)**: Issue đang mở/ưu tiên (`jira_get_my_issues`) và task chưa xong (`lark_list_tasks`)
- *(Chỉ thêm mục hạ tầng/khác nếu `MEMORY.md` hoặc tin nhắn hiện tại yêu cầu rõ ràng)*
```

## Mẫu 8: `/quota`
```markdown
**[FXZ harness] Quota 9Router**
- `[WARN]` `antigravity` / `gemini-4-hydrogen-high` — Còn lại: `45%` | Reset: `15:04 05/12` (ICT)
```
