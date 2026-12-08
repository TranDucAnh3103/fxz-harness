# HEARTBEAT.md

Báo cáo `06:00` & `18:30` do Cron gửi `#daily-report` (`1578719025687433308`).
Mỗi lượt Heartbeat:
1. Gọi `sys_get_vitals(include_services=true, include_docker=false)`.
2. Chỉ cảnh báo nếu `9router.service`, `picoclaw.service`, `webhook-bridge.service`, `mysql.service`, `hscc-api.service`, hoặc `cloudflared-homeserver.service` bị `inactive`/`failed`, HOẶC `ram_avail_mib < 300`, HOẶC `disk_used_pct > 85`.
3. Ổn định → trả đúng `HEARTBEAT_OK`.
