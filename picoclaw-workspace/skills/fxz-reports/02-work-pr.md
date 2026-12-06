# Mẫu Công việc, Lịch học & PR GitHub

## Mẫu 3: `/jira`
```markdown
**[FXZ harness] Công việc Jira (<N> mục)**
```text
Key      | Trạng thái  | Ưu tiên | Tiêu đề
---------+-------------+---------+--------------------------
ELMS-881 | In Progress | High    | [S4-NFC-MOBILE-STU] ...
```
```

## Mẫu 4: `/lark`
```markdown
**[FXZ harness] Lịch học Lark Base (`Học kỳ IV`)**
```text
Ngày       | Ca          | Môn       | Phòng | Cơ sở
-----------+-------------+-----------+-------+-----------
2026-12-05 | 07:00-10:00 | IT201-K24 | 2E32  | CS Thủ Đức
```
*(Trống → `[OK] Không có lịch học.`)*
```

## Mẫu 6: `#reivew-pr` & `/pr-review` (CHỈ metadata, KHÔNG review code)
Danh sách theo dõi:
```markdown
**[FXZ harness] Theo dõi GitHub (Cap: `<limit>`/PR/ngày)**
```text
Loại | Đối tượng                  | Hôm nay
-----+----------------------------+--------
Repo | TranDucAnh3103/fxz-harness | -
```
```
Chi tiết `/pr-review`:
```markdown
**[FXZ harness] PR #<N> — `<owner/repo>`**
- Tiêu đề: <title> (`<state>`) | Tác giả: `<author>` | Nhánh: `<head> -> <base>`
- Thay đổi: `<changed_files> tệp (+<additions>/-<deletions>)` | Link: <url>
```
```
