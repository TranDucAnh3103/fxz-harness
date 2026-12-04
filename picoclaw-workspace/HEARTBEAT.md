# HEARTBEAT / Scheduled Checklists

* **Morning Briefing (08:00 T2-T6, Asia/Ho_Chi_Minh):**
  1. Gọi `jira_get_my_issues(status_category="active", limit=15)`.
  2. Gọi `lark_get_schedule(start_date=TODAY, end_date=TODAY)`.
  3. Gọi `lark_list_tasks(completed=false, limit=15)`.
  4. Tổng hợp thành bản tin buổi sáng ngắn gọn theo 3 mục: (1) Lịch họp hôm nay, (2) Việc Jira ưu tiên, (3) Lark tasks sắp đến hạn.

* **Evening Wrap-up (18:30 T2-T6, Asia/Ho_Chi_Minh):**
  1. Kiểm tra lại việc còn tồn trong ngày từ Jira & Lark.
  2. Gọi `lark_get_schedule` cho ngày mai.
  3. Gửi nhắc việc ngắn gọn cuối ngày.
