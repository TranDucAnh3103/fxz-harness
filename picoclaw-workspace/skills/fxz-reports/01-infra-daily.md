# Mẫu Báo cáo Hạ tầng & Hằng ngày

Mỗi báo cáo < 1.900 ký tự, không emoji Unicode mặc định, liệt kê từng dòng thân thiện mobile (KHÔNG vẽ bảng), nhãn `[OK]`/`[WARN]`/`[CRIT]`/`[ERR]`. Nếu `MEMORY.md` có quy tắc mới hơn từ Stephen thì ưu tiên theo `MEMORY.md`.

## Mẫu 1: `/check-server`
```markdown
**[FXZ harness] Kiểm tra Server `homeserver310306`**
_Thời điểm: HH:MM (ICT)_
- RAM trống: `<avail>/<total> MiB` | Swap trống: `<swap_free>/<swap_total> MiB` | Load: `<load_avg>` | `/`: `<disk_pct>%`
- `[OK]` Active (`N/M`): `<services>` | `[ERR]` *(nếu có)*: `<failed>`
```

## Mẫu 2: `/weather`
```markdown
**[FXZ harness] Thời tiết (<YYYY-MM-DD>)**
- **Thủ Đức**: Hiện tại `28.5 C` | Min/Max `25/33 C` | Mưa `60%` | Mưa rào
```

## Mẫu 5: `/daily-report`, `/morning`, `/evening` (hoặc `"report sáng/chiều/hôm nay"`)
BẮT BUỘC gọi đồng thời các công cụ MCP liên quan (Thời tiết, Lark Base `Học kỳ IV`, Jira, `9Router` quota, WaveLink/MemoStack stats, và VPS `homeserver310306` + Tunnels) để điền đủ tất cả mục bên dưới; mục nào trống hoặc lỗi API phải ghi rõ trạng thái, không chỉ báo cáo riêng VPS:
```markdown
**[FXZ harness] Bản tin <Sáng/Chiều/Tối/Ngày> — <YYYY-MM-DD>**
1. Thời tiết: Thủ Đức `<temp>`, `<condition>`
2. Lark Base (`Học kỳ IV`): `<summary hoặc Không có deadline gấp>`
3. Jira: `<summary các issue đang mở/ưu tiên hoặc Không có issue mới>`
4. `homeserver310306`: RAM `<avail>/<total> MiB`, Load `<load_avg>`, `/` `<disk_pct>%`, Services `<N/M>`.
   - Tunnels: WaveLink `...` | MemoStack `<...>` | NodePilot `<...>`
5. Hệ sinh thái & Quota AI: WaveLink `<số bài>` | MemoStack `<số note>` | 9Router `<mức quota thấp nhất>`
```

## Mẫu 8: `/quota`
```markdown
**[FXZ harness] Quota 9Router**
- `[WARN]` `antigravity` / `gemini-4-hydrogen-high` — Còn lại: `45%` | Reset: `15:04 05/12` (ICT)
```
