# Kiến trúc hệ thống Mework

**Mework** là bộ điều phối trợ lý cá nhân (**Personal Assistant Daemon**) viết bằng Go `1.26.4`, thiết kế theo hai lớp tách bạch: **Mezon-First Core Platform** và **Optional Bundled / Fork Plugins**, kết hợp Unified Coding Agent Runner (`claude`, `codex`, `pi`, `agy`, ...), Blazo OTLP Telemetry và React 19 Dark Ops Dashboard.

---

## 1. Tổng quan Kiến trúc (Core Platform + Optional Plugins)

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="diagrams/system-architecture-dark.svg" />
    <img src="diagrams/system-architecture-light.svg" alt="Mework System Architecture" width="100%" />
  </picture>
</p>

---

## 2. Luồng Human-in-the-Loop Approval & Execution

Mọi tác vụ hướng ngoại đều đi qua `approval.Store` với khoá chống xung đột thao tác (`AcquireAction` -> `409 Conflict`) và bộ nút hành động khai báo động từ từng plugin.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="diagrams/hitl-approval-flow-dark.svg" />
    <img src="diagrams/hitl-approval-flow-light.svg" alt="Human-in-the-Loop Approval and Execution Flow" width="100%" />
  </picture>
</p>

---

## 3. Kiến trúc Optional Native Go Email Pipeline (`internal/email`)

Khi `ENABLED_PLUGINS` có `email_smtp`, toàn bộ luồng đọc thư, phân tích MIME/Contact-Form, lọc zero-token, cache và phân loại AI chạy thuần Go trong `internal/email`. Mặc định hệ thống đẩy thẻ tóm tắt lên Mezon DM & Inbox và chỉ gọi Coding Agent CLI khi người dùng bấm **Tạo Draft** hoặc **Làm lại**.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="diagrams/email-triage-pipeline-dark.svg" />
    <img src="diagrams/email-triage-pipeline-light.svg" alt="Native Go Email Pipeline" width="100%" />
  </picture>
</p>

---

## 4. Phân rã Core Platform vs Optional Plugins

### A. Core Kernel & Schema Contracts (`internal/core`)
- **`types.go` & `interfaces.go`**: Chuẩn hoá `PluginManifest` (`Tier`, `ConfigSchema`, `Commands`, `Triggers`, `Executes`), `ActionNode`, `TriggerNode`, `CommandHandler`, và `StatusReport`.
- **`registry.go`**: `core.Registry` quản lý manifest, route action, và điều phối management commands (`POST /api/v1/plugins/{id}/commands/{cmd}`).
- **`catalog.go`**: `core.CoreManifests()` chỉ khai báo **5 Core Connectors** (`mezon_shadow_bot`, `mezon_bot`, `mezon_cli`, `agent_runner`, `webhook`).

### B. Domain-Agnostic Approval State Machine (`internal/approval`)
- Core chỉ chứa các trạng thái phổ quát: `PENDING_APPROVAL`, `EXECUTING`, `SENDING`, `REWORKING`, `APPROVED`, `REWORKED`, `DISMISSED`, `FAILED`.
- Các trạng thái đặc thù của domain (ví dụ `ARCHIVED` / `SPAM` trong `internal/email/status.go`) do plugin tự định nghĩa và đăng ký qua `RegisterApprovalAction`.
- Bản ghi duyệt chuẩn hoá hiển thị qua `title`, `subtitle`, `badge`, `summary`, `draft_content`, `destination`, `external_url`, `metadata`, `actions[]`.

### C. EventBus & Engine (`internal/eventbus`, `internal/engine`)
- `eventbus.NewBus` khởi tạo không gắn cứng luật PR/Email/Slack; mỗi plugin tự đăng ký rule qua `RegisterRules(...)` và formatter Correlation ID qua `RegisterCorrelationResolver(...)`.
- `engine.Dispatcher` quản lý worker pool, idempotency cache và git worktree isolation.

### D. Optional Bundled Plugins (`internal/plugins/bundled.go`)
- Đọc `ENABLED_PLUGINS` để nạp có chọn lọc `pr_review`, `email_smtp`, `slack_watcher`.
- Nếu `ENABLED_PLUGINS=none`, daemon không khởi tạo ingestor nào, không nạp rule/manifest ngoài Core, và Dashboard chỉ hiển thị 5 Core Connectors.

### E. Unified Agent Runner & Telemetry (`internal/agent`, `internal/telemetry`)
- `internal/agent/runner.go` spawn bất kỳ Coding Agent CLI nào cấu hình qua `AGENT_BIN` (mặc định `claude`; hỗ trợ `codex`, `pi`, `agy`, ...), đẩy trace/logs OTLP về Blazo (`BLAZO_ENDPOINT`) và hỗ trợ hot-reload via `cfg.OnChange`.

### F. Schema-Driven React 19 Dashboard (`web/` -> `internal/dashboard/dist`)
- `ConnectorsPage.tsx` nhóm `Core Platform` vs `Plugins & Extensions` và tự động render form cấu hình từ `config_schema` + nút thao tác từ `commands`.
- `InboxPage.tsx`, `OverviewPage.tsx`, `CommandPalette.tsx`, `AppShell.tsx` hoàn toàn độc lập domain: tự thích nghi theo danh sách plugin đang chạy và danh sách `actions` / `commands` trả về từ backend.
