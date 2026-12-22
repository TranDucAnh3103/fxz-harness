# Mẫu Fallback Mobile-First: Công việc, Lịch học & PR GitHub

> **FALLBACK ONLY:** Nếu Stephen trong tin nhắn hiện tại hoặc `MEMORY.md` yêu cầu định dạng khác, làm đúng theo yêu cầu đó.
> Mặc định: tiêu đề `###`, tách dòng thoáng, không `[FXZ harness]`, không `[OK]/[WARN]/[ERR]`.

## Mẫu 3: `/jira`
```markdown
### 📌 Công việc Jira (<N> mục)

- **<Tiêu đề công việc>** · Đang thực hiện · Ưu tiên cao
  -# <Tên dự án / hạn chót nếu có>
```

## Mẫu 4: `/lark`
```markdown
### 📅 Lịch học (`Học kỳ IV`)

- **<Ngày> (<Giờ học>)** — **<Tên môn học>**
  -# Phòng <Phòng> · <Cơ sở>
```
*(Trống -> `Hôm nay không có lịch học.`)*

## Mẫu 6: `#reivew-pr` & `/pr-review` (CHỈ metadata, KHÔNG review code)
Danh sách theo dõi:
```markdown
### 🔀 Theo dõi GitHub
- **<Tên kho mã nguồn>** — Hôm nay: <số lượt hoặc chưa có>
-# Giới hạn <limit> lượt thông báo mỗi ngày
```
Chi tiết `/pr-review`:
```markdown
### 🔀 <Tiêu đề Pull Request>

**Trạng thái:** <Đang mở / Đã gộp / Đã đóng> · **Kho:** <Tên kho>
-# <Tác giả> · <Nhánh nguồn> → <Nhánh đích> · <changed_files> tệp (+<additions> / -<deletions>)
<url>
```
