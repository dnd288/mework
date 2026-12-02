---
name: pr-review
description: Review Pull Request từ GitHub hoặc Azure DevOps cho developer cá nhân và xuất kết quả chuẩn 4 tag để Mework dựng thẻ duyệt DM kèm câu trả lời qua Mezon Desktop MCP. Dùng khi có yêu cầu review PR hoặc pipeline pr_review kích hoạt.
---

# Personal PR Review Skill

## Khi nào sử dụng
- Khi plugin `pr_review` kích hoạt từ `shadow_bot.onMessage` (tin nhắn trên Mezon có link PR kèm @mention bạn hoặc reply đúng ngữ cảnh).
- Khi bạn chạy thủ công trong Coding Agent CLI (`claude`, `codex`, `pi`, …) hoặc kích hoạt qua nút **Test Webhook** trên Dashboard.

## Quy trình chuẩn

1. **Kiểm tra trạng thái PR trước tiên (Pre-flight Guard)**
   - Với GitHub PR: kiểm tra `gh pr view <pr_url> --json state,title,url,mergeable,reviewDecision`.
   - Nếu PR đã ở trạng thái `MERGED` hoặc `CLOSED`: **DỪNG NGAY** việc submit review lên GitHub/Azure DevOps. Ghi nhận rõ trong summary rằng PR đã được merge/đóng.
2. **Đọc diff và bối cảnh repo**
   - Kiểm tra thay đổi code thực tế (`gh pr diff` hoặc `git diff`), kiểm tra tests, edge cases, concurrency, error handling, và bảo mật (lộ secret, SQLi, XSS, race condition).
   - Không duyệt mù quáng khi chưa đọc file thay đổi.
3. **Phân loại nhận xét theo mức độ**
   - **Blocker**: Lỗi logic, crash, data race, lỗ hổng bảo mật, hoặc mất dữ liệu bắt buộc phải sửa.
   - **Major**: Sai hợp đồng API/type, thiếu error handling quan trọng, hiệu năng kém rõ rệt, thiếu test cho nhánh chính.
   - **Minor**: Naming, refactor nhỏ, clean code, comment.
4. **Submit review lên nền tảng code (chỉ khi PR vẫn `OPEN`)**
   - Chọn mức độ tương ứng (`COMMENT`, `REQUEST_CHANGES`, hoặc `APPROVE` theo quy chuẩn repo).
5. **Xuất kết quả cuối cùng đúng 4 tag bắt buộc**

## Định dạng Output bắt buộc (Pipeline Contract)

Luôn kết thúc câu trả lời cuối cùng với đúng 4 dòng marker sau (không bọc markdown code fence quanh marker, **không** chèn đường dẫn `file:///` local):

```text
===PR_SUMMARY===
(1-3 dòng tóm tắt ngắn gọn PR làm gì, thuộc issue/ticket nào nếu có, thay đổi chính ở đâu)
===VERDICT===
APPROVED | APPROVED_WITH_SUGGESTIONS | REQUEST_CHANGES | COMMENT
===COMMENTS_OVERVIEW===
(Tổng quan các nhận xét: số lượng Blocker / Major / Minor và các điểm đáng chú ý nhất, hoặc 'Không có issue cần sửa' nếu clean; kèm link review trên GitHub/Azure DevOps nếu có)
===MEZON_REPLY===
(1 đoạn ngắn gọn bằng Tiếng Việt để reply người request trên Mezon: nêu rõ Verdict Approved / Request Changes, tóm tắt nhanh điểm cần chú ý nếu có, kèm link PR/review)
```

## Guardrails
- `===VERDICT===` chỉ chứa đúng 1 trong 4 giá trị: `APPROVED`, `APPROVED_WITH_SUGGESTIONS`, `REQUEST_CHANGES`, `COMMENT`.
- Không tự ý nhắn tin trên Mezon; Daemon sẽ gửi thẻ DM cho bạn qua **Mezon Bot (SDK)** để bạn bấm duyệt (`Trả lời`, `Ignore`, `Làm lại`) trước khi **Mezon CLI MCP (:3179)** gửi thay mặt tài khoản thật.
