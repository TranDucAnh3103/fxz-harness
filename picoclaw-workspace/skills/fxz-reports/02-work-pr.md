# Mẫu Công việc, Lịch học & PR GitHub

Mỗi báo cáo liệt kê từng dòng thân thiện mobile, KHÔNG vẽ bảng. Quy tắc trong `MEMORY.md` luôn được ưu tiên cao nhất.

## Mẫu 3: `/jira`
```markdown
**[FXZ harness] Công việc Jira (<N> mục)**
- `ELMS-881` | `In Progress` | `High` — `[S4-NFC-MOBILE-STU] ...`
```

## Mẫu 4: `/lark`
```markdown
**[FXZ harness] Lịch học Lark Base (`Học kỳ IV`)**
- `2026-12-05` (`07:00-10:00`) — `IT201-K24` | Phòng: `2E32` | `CS Thủ Đức`
```
*(Trống → `[OK] Không có lịch học.`)*

## Mẫu 6: `#reivew-pr` & `/pr-review` (CHỈ metadata, KHÔNG review code)
Danh sách theo dõi:
```markdown
**[FXZ harness] Theo dõi GitHub (Cap: `<limit>`/PR/ngày)**
- `Repo` — `TranDucAnh3103/fxz-harness` | Hôm nay: `-`
```
Chi tiết `/pr-review`:
```markdown
**[FXZ harness] PR #<N> — `<owner/repo>`**
- Tiêu đề: <title> (`<state>`) | Tác giả: `<author>` | Nhánh: `<head> -> <base>`
- Thay đổi: `<changed_files> tệp (+<additions>/-<deletions>)` | Link: <url>
```
