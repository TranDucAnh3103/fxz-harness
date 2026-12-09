# Mẫu Fallback: Công việc, Lịch học & PR GitHub

> **FALLBACK ONLY:** Nếu Stephen trong tin nhắn hiện tại hoặc `MEMORY.md` yêu cầu định dạng khác, làm đúng theo yêu cầu của Stephen.
> Mặc định: không tiền tố `[FXZ harness]`, không `[OK]/[WARN]/[ERR]`, không vẽ bảng, dùng `>` blockquote gọn đẹp.

## Mẫu 3: `/jira`
```markdown
📌 **Công việc Jira (<N> mục)**
> - **ELMS-881** · `In Progress` · Ưu tiên `High` — `[S4-NFC-MOBILE-STU] ...`
```

## Mẫu 4: `/lark`
```markdown
📅 **Lịch học Lark Base (`Học kỳ IV`)**
> - **2026-12-05 (07:00–10:00)** — `IT201-K24` · Phòng `2E32` · `CS Thủ Đức`
```
*(Trống -> `Hôm nay không có lịch học.`)*

## Mẫu 6: `#reivew-pr` & `/pr-review` (CHỈ metadata, KHÔNG review code)
Danh sách theo dõi:
```markdown
🔀 **Theo dõi GitHub** (giới hạn <limit> lượt/PR/ngày)
> - `TranDucAnh3103/fxz-harness` — Hôm nay: -
```
Chi tiết `/pr-review`:
```markdown
🔀 **PR #<N>** — `<owner/repo>`
> **Tiêu đề:** <title> (`<state>`)
> Tác giả: `<author>` · `<head> → <base>` · `<changed_files> tệp (+<additions> / -<deletions>)`
<url>
```
