---
name: fxz-reports
description: "Mẫu FALLBACK Mobile-First cho báo cáo FXZ harness (/check-server, /weather, /daily-report, /morning, /evening, /quota, /jira, /lark, /pr-review, #reivew-pr, /memory, /reflect, /yt-list, /wl-stats, WaveLink, MemoStack, NodePilot)."
---

# Mẫu Báo cáo Mobile-First (Fallback Only)

> **QUY TẮC ƯU TIÊN TUYỆT ĐỐI:**
> 1. **Tin nhắn hiện tại của Stephen** có yêu cầu trình bày riêng -> **LÀM ĐÚNG 100% THEO YÊU CẦU ĐÓ**, bỏ qua toàn bộ mẫu bên dưới!
> 2. **Quy tắc trong `MEMORY.md` (`preference`)** -> ghi đè mẫu mặc định ở phần còn lại.
> 3. **Các file mẫu dưới đây** -> **CHỈ LÀ FALLBACK MẶC ĐỊNH**: dùng tiêu đề `###`, tách dòng thoáng, in đậm số liệu chính, đưa chi tiết phụ xuống `-#`, **KHÔNG** bọc hàng chục dòng trong `>` blockquote, bỏ `[FXZ harness]` và `[OK]/[WARN]/[ERR]`.

Đọc đúng file hướng dẫn tương ứng khi cần mẫu fallback:
- `skills/fxz-reports/01-infra-daily.md` — Mẫu fallback `/check-server`, `/weather`, `/daily-report`, `/morning`, `/evening`, `/quota`
- `skills/fxz-reports/02-work-pr.md` — Mẫu fallback `/jira`, `/lark`, `#reivew-pr` & `/pr-review` (chỉ metadata PR)
- `skills/fxz-reports/03-ecosystem-memory.md` — Mẫu fallback `/memory`, `/reflect`, WaveLink/YouTube, MemoStack, NodePilot
