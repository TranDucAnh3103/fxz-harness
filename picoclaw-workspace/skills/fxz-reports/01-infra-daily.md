# Mẫu Báo cáo Hạ tầng & Hằng ngày

Mỗi báo cáo < 1.900 ký tự, không emoji Unicode mặc định, bảng bọc trong ```` ```text ... ``` ````, nhãn `[OK]`/`[WARN]`/`[CRIT]`/`[ERR]`.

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
```text
Khu vực | Hiện tại | Min/Max | Mưa | Trạng thái
--------+----------+---------+-----+------------
Thủ Đức | 28.5 C   | 25/33 C | 60% | Mưa rào
```
```

## Mẫu 5: `/daily-report`, `/morning`, `/evening`
```markdown
**[FXZ harness] Bản tin <Sáng/Tối/Ngày> — <YYYY-MM-DD>**
1. Thời tiết: ...
2. Lark Base (`Học kỳ IV`): ...
3. Jira: ...
4. `homeserver310306`: RAM `<avail>/<total> MiB`, Load `<load_avg>`, `/` `<disk_pct>%`, Services `<N/M>`. Tunnels: WaveLink/MemoStack/NodePilot.
```

## Mẫu 8: `/quota`
```markdown
**[FXZ harness] Quota 9Router**
```text
Mức    | Provider    | Model                  | Còn lại | Reset (ICT)
-------+-------------+------------------------+---------+------------
[WARN] | antigravity | gemini-4-hydrogen-high | 45%     | 15:04 05/12
```
```
