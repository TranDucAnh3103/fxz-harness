# HEARTBEAT.md — Giám sát Sức khỏe Định kỳ

Báo cáo buổi sáng (`06:00`) và cuối ngày (`18:30`) do Cron jobs đảm nhiệm gửi thẳng vào `#daily-report` (`1578719025687433308`).

Ở mỗi lượt Heartbeat nền:
1. Gọi `sys_get_vitals(include_services=true, include_docker=false)`.
2. Chỉ phát cảnh báo nếu phát hiện bất thường nghiêm trọng:
   - Bất kỳ dịch vụ lõi nào (`9router.service`, `picoclaw.service`, `webhook-bridge.service`, `mysql.service`, `hscc-api.service`, `tunnel-*`) bị `inactive` / `failed`, HOẶC
   - `ram_avail_mib < 300`, HOẶC
   - `disk_root_used_pct > 85`.
3. Nếu mọi thứ ổn định, chỉ trả về đúng `HEARTBEAT_OK`.
