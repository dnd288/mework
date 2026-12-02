# Starter Personal Skills Pack

Thư mục `skills/` chứa bộ kỹ năng cá nhân chuẩn hoá theo định dạng mở `SKILL.md` (tương thích mọi Coding Agent hỗ trợ Agent Skills như Claude Code, Codex, OpenCode, Pi, Antigravity CLI, …) để **Mework** chạy như một **trợ lý cá nhân hóa** trên nền Mezon-First Core + Plugin Kernel.

## Danh sách Skills đi kèm

| Skill | Đường dẫn | Mục đích | Plugin liên kết |
| --- | --- | --- | --- |
| **PR Review** | [`skills/pr-review/SKILL.md`](pr-review/SKILL.md) | Review GitHub / Azure DevOps PR, tự check trạng thái OPEN trước khi submit và trả về đúng 4 tag cho Mezon Bot / Desktop MCP | `pr_review` (`shadow_bot.onMessage`, `POST /api/v1/webhook`) |
| **Email Triage & Draft** | [`skills/email-triage/SKILL.md`](email-triage/SKILL.md) | Phân tích email từ plugin `email_smtp` (`internal/email`), đánh giá mức độ khẩn cấp và sinh `===SUMMARY===` + `===DRAFT_REPLY===` | `email_smtp` (`email_triage`, nút Tạo / Làm lại Draft) |
| **Daily Brief** | [`skills/daily-brief/SKILL.md`](daily-brief/SKILL.md) | Tổng hợp nhanh việc cần duyệt (Pending Approvals), jobs đang chạy và trạng thái connectors/plugins từ API cục bộ | Tuỳ biến chạy trực tiếp bằng Coding Agent hoặc cron |

## Cách cài đặt / kích hoạt cho Coding Agent

### 1. Cài vào repo dự án hoặc thư mục skills của Coding Agent bạn dùng

Phần lớn các Coding Agent đọc trực tiếp thư mục `.agents/skills/` trong repository đang làm việc, hoặc thư mục skills toàn cục riêng của từng công cụ (ví dụ `~/.claude/skills/` cho Claude Code, `~/.codex/skills/`, `~/.config/opencode/skills/`, v.v.):

```bash
# Cách A (khuyến nghị, độc lập agent): symlink vào .agents/skills/ trong workspace/repo mục tiêu
mkdir -p .agents/skills
ln -sfn "$(pwd)/skills/pr-review"    .agents/skills/pr-review
ln -sfn "$(pwd)/skills/email-triage" .agents/skills/email-triage
ln -sfn "$(pwd)/skills/daily-brief"  .agents/skills/daily-brief

# Cách B: symlink vào thư mục skills của Coding Agent bạn đang sử dụng
SKILLS_DIR="${AGENT_SKILLS_DIR:-$HOME/.agents/skills}"
mkdir -p "$SKILLS_DIR"
ln -sfn "$(pwd)/skills/pr-review"    "$SKILLS_DIR/pr-review"
ln -sfn "$(pwd)/skills/email-triage" "$SKILLS_DIR/email-triage"
ln -sfn "$(pwd)/skills/daily-brief"  "$SKILLS_DIR/daily-brief"
```

### 2. Tuỳ chỉnh Prompt Template trong Runtime Settings
Ngoài việc cài đặt dưới dạng `SKILL.md`, bạn có thể trỏ prompt của từng plugin ngay trong Dashboard (**Kết nối & Plugins**) hoặc `workflow-settings.json` (dưới mục `plugins.<plugin_id>`):

- **`pr_review_prompt`** (trong `plugins.pr_review`): Ví dụ `/pr-review {{pr_url}}` hoặc chỉ dẫn agent dùng skill `pr-review`.
- **`email_triage_prompt`** (trong `plugins.email_smtp`): Chỉ thị tóm tắt và phong cách soạn draft reply cho `email_triage`.

## Nguyên tắc thiết kế Skill cho Mework

1. **Giữ đúng hợp đồng Output Tags**: Các pipeline như `internal/pipelines/pr_review.go` và `internal/pipelines/email_triage.go` parse kết quả dựa trên marker `===...===`. Mọi tuỳ chỉnh skill cần giữ nguyên tên marker của pipeline tương ứng.
2. **An toàn Human-in-the-Loop**: Không tự động reply trên Mezon, không tự động gửi SMTP, không tự động reply Slack khi chưa qua tầng `internal/approval` (bấm nút trên Mezon DM hoặc Dashboard Inbox).
3. **Không chèn đường dẫn nội bộ**: Câu trả lời gửi ra ngoài không được chứa đường dẫn `file:///...` cục bộ.
