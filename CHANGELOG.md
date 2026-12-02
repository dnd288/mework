# Changelog

Mọi thay đổi đáng chú ý của Core (`internal/`, `web/`, `cmd/`) được ghi nhận tại đây theo chuẩn [Semantic Versioning](https://semver.org/).

- **`CoreVersion` (`MAJOR.MINOR.PATCH`):** Phiên bản phát hành chính thức của **Mework** daemon.
- **`PluginAPIVersion` (`v1`):** Hợp đồng ổn định cho gói mở rộng bên trong `extensions/` (`core.Registry`, `engine.Pipeline`, `approval.Store`, `telemetry.Client`, `eventbus.Bus`). Chỉ tăng khi có breaking change trên interface plugin.

---

## [v0.1.0] — Initial Public Release

- **Core Version:** `0.1.0`
- **Plugin API Version:** `v1`

### Highlights
- **Mezon-First Core + Modular Optional Plugins (`internal/core`, `internal/plugins`, `ENABLED_PLUGINS`):** 5 Core Connectors (`mezon_shadow_bot`, `mezon_bot`, `mezon_cli`, `agent_runner`, `webhook`) tách biệt khỏi các bundled plugins tuỳ chọn (`pr_review`, `email_smtp`, `slack_watcher`). Đặt `ENABLED_PLUGINS=none` để chạy Core thuần tuý.
- **Domain-Agnostic HITL Approval Store (`internal/approval`, `POST /api/v1/approvals/{job_id}/actions/{action}`):** Khoá chống xung đột thao tác đồng thời (`AcquireAction` → `409 Conflict`), hỗ trợ mọi plugin tự khai báo action buttons, metadata và `draft_content` thông qua `RegisterApprovalAction`.
- **Schema-Driven `RuntimeSettings` & Dynamic Dashboard (`ConfigSchema`, `POST /api/v1/plugins/{id}/commands/{command}`):** Core settings + `plugins[plugin_id]`; giao diện React 19 tự sinh form cấu hình, nút lệnh và Quick Actions (`⌘K`) từ manifest backend.
- **Fork Extensions (`extensions/`):** Hỗ trợ fork repo, viết plugin riêng trong `extensions/` thông qua `extensions.RegisterAll(ctx)` + `GET /api/v1/version` + `--version` mà vẫn nâng cấp Core sạch sẽ theo release tag.
- **Unified Coding Agent Runner (`internal/agent`) & Blazo Telemetry (`internal/telemetry`):** Agent-agnostic (mặc định `AGENT_BIN=claude`; hỗ trợ `claude`, `codex`, `pi`, `agy`, ...) kèm OTLP traces/logs hot-reload.
- **Embedded React 19 Web Dashboard (`web/` → `internal/dashboard/dist`):** TypeScript + Vite 6 + Tailwind CSS v4 + Zustand + Dark Ops design tokens (`design-system/tokens.css`).
