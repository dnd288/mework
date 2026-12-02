---
name: email-triage
description: Đọc nội dung email đã được phân loại qua IMAP/SMTP, tóm tắt trọng tâm bằng Tiếng Việt và soạn bản nháp email trả lời chuyên nghiệp theo đúng contract ===SUMMARY=== và ===DRAFT_REPLY===.
---

# Personal Email Triage & Draft Skill

## Khi nào sử dụng
- Khi pipeline `email_triage` chạy ở chế độ tạo draft (`generate_draft=true`) hoặc khi người dùng bấm **Làm lại / Tạo Draft Reply** trên Mezon DM hoặc Dashboard Inbox.
- Khi cần phân loại nhanh độ ưu tiên giữa `URGENT_CLIENT_WORK`, `BUSINESS_LEAD`, `HR_INTERNAL` hay thông tin tham khảo.

## Quy trình xử lý

1. **Xác định ngữ cảnh người gửi & mục đích**
   - Đọc kỹ `category`, `reason`, `from_display`, `reply_to`, `subject`, và toàn bộ `emailBody`.
   - Nhận diện ngôn ngữ người gửi (Tiếng Việt, Tiếng Anh, Nhật...) để soạn bản nháp cùng ngôn ngữ.
2. **Tóm tắt hành động cho chủ hộp thư (`===SUMMARY===`)**
   - Viết 2-4 gạch đầu dòng bằng Tiếng Việt:
     - Ai gửi và yêu cầu cụ thể là gì?
     - Có deadline, lịch họp, báo giá, hoặc bug/incident khẩn cấp nào không?
     - Hành động đề xuất (trả lời xác nhận, chuyển tiếp, hay chỉ FYI/lưu trữ).
3. **Soạn bản nháp phản hồi (`===DRAFT_REPLY===`)**
   - Giọng văn lịch sự, rõ ràng, ngắn gọn, sẵn sàng gửi đi qua SMTP mà không cần sửa nhiều.
   - Tuyệt đối không bịa số liệu, giá tiền, ngày cam kết, hay tài liệu đính kèm nếu không có trong nội dung gốc; dùng placeholder rõ ràng dạng `[điền thời gian phù hợp]` nếu thiếu thông tin.
   - Không thêm lời giải thích meta như "Dưới đây là bản nháp..." vào trong `===DRAFT_REPLY===`.

## Định dạng Output bắt buộc (Pipeline Contract)

Kết thúc phản hồi theo đúng 2 dòng tag sau:

```text
===SUMMARY===
• (Gạch đầu dòng 1: nội dung cốt lõi)
• (Gạch đầu dòng 2: mức độ khẩn cấp / deadline)
• (Gạch đầu dòng 3: đề xuất bước tiếp theo)
===DRAFT_REPLY===
(Chỉ nội dung thân email trả lời hoàn chỉnh bằng cùng ngôn ngữ với người gửi, sẵn sàng gửi qua SMTP)
```

## Guardrails
- Không tự ý gửi SMTP trong quá trình chạy skill. Daemon sẽ lưu bản nháp vào `internal/approval` Store và chờ bạn duyệt (hoặc chỉnh sửa trực tiếp trên Dashboard Inbox) trước khi gửi SMTP trực tiếp hoặc `Archive`.
