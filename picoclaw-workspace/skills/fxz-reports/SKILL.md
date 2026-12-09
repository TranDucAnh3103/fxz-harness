---
name: fxz-reports
description: "Mẫu FALLBACK mặc định cho báo cáo FXZ harness (/check-server, /weather, /daily-report, /morning, /evening, /quota, /jira, /lark, /pr-review, #reivew-pr, /memory, /reflect, /yt-list, /wl-stats, WaveLink, MemoStack, NodePilot)."
---

# Mẫu Báo cáo Mặc định (Fallback Only)

> **QUY TẮC ƯU TIÊN TUYỆT ĐỐI:**
> 1. **Tin nhắn hiện tại của Stephen** có yêu cầu trình bày riêng (kẻ bảng, 1 câu, JSON, liệt kê chi tiết, tiếng Anh, có/không emoji...) -> **LÀM ĐÚNG 100% THEO YÊU CẦU ĐÓ**, bỏ qua toàn bộ mẫu trong thư mục này!
> 2. **Quy tắc trong `MEMORY.md` (`preference`)** -> ghi đè mọi mẫu mặc định ở phần còn lại.
> 3. **Các file mẫu dưới đây** -> **CHỈ LÀ FALLBACK MẶC ĐỊNH** khi 1 & 2 không chỉ định khác. Bỏ tiền tố `[FXZ harness]`, bỏ `[OK]/[WARN]/[CRIT]/[ERR]`, dùng `>` blockquote gọn đẹp dễ đọc trên điện thoại.

Chỉ đọc file con tương ứng khi cần mẫu fallback:
- `skills/fxz-reports/01-infra-daily.md` — Mẫu fallback `/check-server`, `/weather`, `/daily-report`, `/morning`, `/evening`, `/quota`
- `skills/fxz-reports/02-work-pr.md` — Mẫu fallback `/jira`, `/lark`, `#reivew-pr` & `/pr-review` (chỉ metadata PR)
- `skills/fxz-reports/03-ecosystem-memory.md` — Mẫu fallback `/memory`, `/reflect`, WaveLink/YouTube, MemoStack, NodePilot
