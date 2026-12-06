---
name: fxz-reports
description: "Định dạng mẫu báo cáo FXZ harness (/check-server, /weather, /daily-report, /morning, /evening, /quota, /jira, /lark, /pr-review, #reivew-pr, /memory, /reflect, /yt-list, /wl-stats, WaveLink, MemoStack, NodePilot). Đọc file con qua read_file khi xuất báo cáo."
---

# Mẫu Báo cáo FXZ harness

> **Quy tắc ưu tiên:** Quy tắc trình bày trong `MEMORY.md` (`preference`) luôn **ghi đè** mọi mẫu trong thư mục này. Mặc định dùng **danh sách liệt kê từng dòng thân thiện mobile**, **KHÔNG vẽ bảng** (kể cả Markdown table hay ASCII table).

Đọc đúng file hướng dẫn tương ứng bằng `read_file` trước khi xuất báo cáo:
- `skills/fxz-reports/01-infra-daily.md` — Mẫu `/check-server`, `/weather`, `/daily-report`, `/morning`, `/evening`, `/quota`
- `skills/fxz-reports/02-work-pr.md` — Mẫu `/jira`, `/lark`, `#reivew-pr` & `/pr-review` (chỉ metadata PR)
- `skills/fxz-reports/03-ecosystem-memory.md` — Mẫu `/memory`, `/reflect`, WaveLink/YouTube, MemoStack, NodePilot
