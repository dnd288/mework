# Cấu hình & Vận hành Mework

Tất cả cấu hình có thể truyền qua file `.env`, biến môi trường hệ thống, `workflow-settings.json`, hoặc chỉnh nóng trên Dashboard (**Kết nối & Plugins**, gọi `PUT /api/v1/dashboard/config`).

---

## 1. Bảo mật & Schema-Driven Settings (`workflow-settings.json`)

- Cấu trúc `RuntimeSettings` gồm **Core settings** (`agent_*`, `mezon_*`, `blazo_*`, `enabled_plugins`) và **`plugins: { "<plugin_id>": { ... } }`** tương ứng với `ConfigSchema` của từng plugin.
- **Tương thích ngược tự động:** Khi đọc `workflow-settings.json` có các key phẳng cũ (`pr_*`, `email_*`, `slack_*`, `github_username`, `repo_map`), `config.DecodeRuntimeSettings` tự động gom chúng vào `plugins[plugin_id]` nên bạn không mất cấu hình cũ khi nâng cấp Core.
- **Mặc định an toàn:** Mọi trường secret/token (`mezon_shadow_bot_token`, `mezon_bot_token`, hay field chứa `token`/`secret`/`api_key`/`password` trong `plugins`) **không bị ghi plaintext** vào `workflow-settings.json` trừ khi bật `PERSIST_SECRETS_IN_SETTINGS=true`.

---

## 2. Bảng biến môi trường chính

### Core Platform & Plugin Selection
| Biến | Mặc định | Mô tả |
| --- | --- | --- |
| `ENABLED_PLUGINS` | `pr_review,email_smtp,slack_watcher` | Danh sách bundled plugins được kích hoạt (CSV). Đặt `none` để chạy Core thuần tuý |
| `HTTP_PORT` | `8080` | Cổng HTTP API & Web Dashboard |
| `WORKFLOW_SETTINGS_FILE` | `workflow-settings.json` | File lưu runtime settings phi-bí-mật |
| `PERSIST_SECRETS_IN_SETTINGS` | `false` | Bật `true` nếu muốn lưu cả token/secret vào `workflow-settings.json` |
| `WORKER_POOL_SIZE` | `2` | Số worker chạy song song trong `engine.Dispatcher` |
| `AGENT_BIN` | `claude` | Coding agent CLI (`claude`, `codex`, `pi`, `agy`, hoặc đường dẫn đầy đủ) |
| `AGENT_TIMEOUT` | `15m` | Timeout tối đa cho mỗi lần chạy agent |
| `AGENT_STREAM_JSON` | `true` | Bật JSON stream codec để đẩy tool/LLM span về Blazo |
| `BLAZO_ENABLED` / `BLAZO_ENDPOINT` | `true` / `http://127.0.0.1:4318` | Bật/tắt và địa chỉ OTLP collector |

### Mezon Dual-Bot & Desktop MCP (Core)
| Biến | Mặc định | Mô tả |
| --- | --- | --- |
| `MEZON_CLI_BIN` | `mezon` | Binary Mezon CLI gọi MCP server của Mezon Desktop (`:3179`) |
| `MEZON_SEND_CMD` | `""` | Custom shell fallback template khi gửi tin nhắn (`%s` channelID, `%s` content) |
| `SHADOW_BOT_ENABLED` | `true` | Bật/tắt Shadow Bot listener |
| `MEZON_SHADOW_BOT_ID` / `MEZON_SHADOW_BOT_TOKEN` | `""` | Thông tin Shadow Bot |
| `MEZON_BOT_ID` / `MEZON_BOT_TOKEN` | `""` | Thông tin Mework Bot (SDK) gửi thẻ DM HITL |
| `MEZON_OWNER_ID` / `MEZON_OWNER_USERNAME` | `""` | User ID / username của chủ sở hữu |
| `MEZON_TARGET_CLAN_ID` / `MEZON_CHANNEL_ALLOWLIST` | `""` | Clan ID & danh sách Channel ID allowlist (CSV) |

### Optional Bundled Plugins (`pr_review`, `email_smtp`, `slack_watcher`)
- **`pr_review`**: `GITHUB_USERNAME`, `REPOS_BASE_DIR`, `REPO_MAP`, `CHANNEL_REPO_MAP`, `PR_CHECK_INTERVAL`, `PR_REVIEW_PROMPT`.
- **`email_smtp`**: `EMAIL_ENABLED`, `EMAIL_POLL_INTERVAL`, `EMAIL_ACCOUNT`, `EMAIL_MAILBOX`, `EMAIL_CLASSIFIER_PROVIDER` (`auto` | `jev` | `openai`), `IMAP_*` / `SMTP_*` (hoặc `~/.config/mework/imap.json`), `TYPESAFE_API_KEY`, `EMAIL_LLM_*`, `EMAIL_TRIAGE_PROMPT`.
- **`slack_watcher`**: `SLACK_ENABLED`, `SLACK_TOKEN`, `SLACK_CHANNEL_IDS`, `SLACK_POLL_INTERVAL`, `SLACK_REQUIRE_MENTION`, `SLACK_WATCH_USER_ID`, `SLACK_KEYWORDS`.

---

## 3. HTTP API Endpoints

| Method & Path | Chức năng |
| --- | --- |
| `GET /`, `GET /dashboard`, `GET /assets/*` | Web Dashboard nhúng (`internal/dashboard/dist`) |
| `GET /health` | Health check daemon & `version` |
| `GET /api/v1/version` | Trả về `core_version`, `plugin_api_version`, `commit`, `go_version` |
| `GET /api/v1/catalog` | Danh mục Core Connectors + Active Plugins (gồm `config_schema` và `commands`) |
| `GET /api/v1/dashboard/state` | Snapshot tổng hợp (`config`, `pipelines`, `approvals`, `ingestors`, `event_rules`, ...) |
| `GET /api/v1/dashboard/stream` | SSE luồng cập nhật real-time |
| `PUT /api/v1/dashboard/config` | Lưu Core & `plugins` settings (hot-reload) |
| `PUT /api/v1/events/rules` | Bật/tắt luật EventBus |
| `POST /api/v1/plugins/{id}/commands/{command}` | Gọi management/sync command của một connector hoặc plugin |
| `POST /api/v1/webhook` | Kích hoạt pipeline qua HTTP POST |
| `GET /api/v1/approvals` | Liệt kê thẻ duyệt kèm `actions[]` và metadata chuẩn hoá |
| `PUT /api/v1/approvals/{job_id}/draft` | Cập nhật `draft_content` trước khi phê duyệt |
| `POST /api/v1/approvals/{job_id}/actions/{action}` | Thực thi bất kỳ approval action nào do plugin/core đăng ký (chống race `409 Conflict`) |

*(Các route legacy `/api/v1/email/sync`, `/api/v1/slack/sync`, `/api/v1/ingestors/*`, `/api/v1/approvals/{job_id}/{approve,archive,spam,rework,dismiss}` vẫn được giữ tương thích ngược.)*

---

## 4. Đồng bộ Design System & Chạy Test

```bash
./scripts/sync_design_tokens.sh
make test
make build
```
