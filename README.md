<div align="center">

# Mework

**Trợ lý tự động hoá cá nhân mã nguồn mở xoay quanh hệ sinh thái Mezon**

*Một binary Go duy nhất gồm Mezon-First Core (Dual-Bot, Desktop MCP `:3179`, Plugin/Schema Kernel, Generic HITL Approval Store, Coding Agent Runner, Blazo OTLP & React 19 UI), đi kèm các plugin tuỳ chọn (`pr_review`, `email_smtp`, `slack_watcher`).*

<p>
  <a href="CHANGELOG.md"><img src="https://img.shields.io/badge/Core-v0.1.0-0EA5E9?style=flat-square" alt="Core v0.1.0" /></a>
  <a href="extensions/README.md"><img src="https://img.shields.io/badge/Plugin_API-v1-10B981?style=flat-square" alt="Plugin API v1" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.26.4-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26.4" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB?style=flat-square&logo=react&logoColor=111827" alt="React 19" /></a>
  <a href="https://tailwindcss.com/"><img src="https://img.shields.io/badge/Tailwind_CSS-v4-06B6D4?style=flat-square&logo=tailwindcss&logoColor=white" alt="Tailwind CSS v4" /></a>
  <img src="https://img.shields.io/badge/Plugins-Modular_%26_Schema_Driven-22C55E?style=flat-square" alt="Modular & Schema Driven" />
  <img src="https://img.shields.io/badge/Telemetry-Blazo_OTLP-8B5CF6?style=flat-square" alt="Blazo OTLP" />
  <img src="https://img.shields.io/badge/Deploy-Single_Binary-F59E0B?style=flat-square" alt="Single Binary" />
</p>

<p>
  <a href="#kiến-trúc-tổng-quan">Kiến trúc</a> &nbsp;·&nbsp;
  <a href="#luồng-thực-thi--human-in-the-loop">Luồng HITL</a> &nbsp;·&nbsp;
  <a href="#core-platform-vs-optional-plugins">Core vs Plugins</a> &nbsp;·&nbsp;
  <a href="#web-dashboard-react-19--dark-ops">Web Dashboard</a> &nbsp;·&nbsp;
  <a href="#bắt-đầu-nhanh-quick-start">Quick Start</a> &nbsp;·&nbsp;
  <a href="#fork-tự-xây-plugin--nâng-cấp-core">Fork & Plugins</a> &nbsp;·&nbsp;
  <a href="#starter-personal-skills-pack">Skills Pack</a>
</p>

</div>

---

## Kiến trúc tổng quan

Toàn bộ daemon tách bạch rõ **Core Platform** và **Optional Plugins**:

- **Core Platform (`internal/core`, `eventbus`, `engine`, `approval`, `agent`, `mezonbot`, `telemetry`, `web/`):** Cung cấp 5 Core Connectors (`mezon_shadow_bot`, `mezon_bot`, `mezon_cli`, `agent_runner`, `webhook`), `EventBus` rỗng để plugin tự đăng ký luật, `approval.Store` tổng quát (không gắn cứng trạng thái email hay PR), runner gọi bất kỳ Coding Agent CLI nào (`claude`, `codex`, `pi`, `agy`, ...), và Web Dashboard tự sinh form cấu hình từ `PluginManifest.ConfigSchema`.
- **Optional Bundled Plugins (`internal/plugins`):** `pr_review` (tự động review PR), `email_smtp` (Native Go IMAP/SMTP + Classifier), và `slack_watcher` là **các plugin đóng gói sẵn tuỳ chọn**. Bạn có thể bật/tắt bất kỳ plugin nào qua `ENABLED_PLUGINS` — đặt `ENABLED_PLUGINS=none` để chạy Core thuần tuý không mang theo logic Email, Slack hay PR Review.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/system-architecture-dark.svg" />
    <img src="docs/diagrams/system-architecture-light.svg" alt="Mework System Architecture" width="100%" />
  </picture>
</p>

> Xem thêm phân tích từng package và sơ đồ **Native Go Email Plugin (`internal/email`)** tại [`docs/architecture.md`](docs/architecture.md).

---

## Luồng thực thi & Human-in-the-Loop

Mọi hành động hướng ngoại của Core hoặc Plugin đều đi qua máy trạng thái duyệt tổng quát trong `internal/approval` (`PENDING_APPROVAL` → `EXECUTING` / `SENDING` → `APPROVED` / `DISMISSED` / `REWORKED` / `FAILED`, cùng trạng thái mở rộng do từng plugin tự định nghĩa).

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/hitl-approval-flow-dark.svg" />
    <img src="docs/diagrams/hitl-approval-flow-light.svg" alt="Human-in-the-Loop Approval and Execution Flow" width="100%" />
  </picture>
</p>

- **Anti-Conflict Approval Lock (`409 Conflict`):** `AcquireAction` ngăn chặn gửi trùng khi bấm duyệt đồng thời trên Mezon DM và Web Dashboard Inbox.
- **Pluggable Approval Actions (`POST /api/v1/approvals/{job_id}/actions/{action}`):** Mỗi plugin tự khai báo danh sách nút bấm (`actions[]`), mô tả bản nháp (`draft_content`), đích nhận (`destination`) và callback xử lý qua `RegisterApprovalAction`.
- **Tài khoản thật qua Mezon MCP (`:3179`):** Reply qua Mezon được thực thi dưới quyền tài khoản Mezon Desktop thật khi bạn xác nhận.

---

## Core Platform vs Optional Plugins

### Core Platform (Luôn sẵn có)
| Thành phần | Vai trò |
| --- | --- |
| **Mezon Dual-Bot & Desktop MCP** (`internal/mezonbot`) | Shadow Bot lắng nghe channel; Assistant Bot SDK gửi DM tương tác HITL; Mezon CLI MCP (`:3179`) gửi tin nhắn bằng tài khoản thật. |
| **Plugin Kernel & Dynamic Config** (`internal/core`, `internal/config`) | Quản lý `PluginManifest` (`ConfigSchema`, `Commands`), cấu hình lõi + bucket `plugins[plugin_id]` (migrate tự động file cấu hình phẳng cũ). |
| **EventBus & Engine Dispatcher** (`internal/eventbus`, `internal/engine`) | Correlation context, worker pool, idempotency cache, và optional git worktree isolation. |
| **Unified Coding Agent Runner & Blazo** (`internal/agent`, `internal/telemetry`) | Chạy bất kỳ Coding Agent CLI nào (`claude`, `codex`, `pi`, `agy`, ...) với `stream-json` codec và đẩy OTLP trace về Blazo (`BLAZO_ENDPOINT`). |
| **HTTP Webhook & REST/SSE API** (`internal/ingress`) | Cổng `POST /api/v1/webhook` (hỗ trợ `HMAC-SHA256`), `/api/v1/catalog`, `/api/v1/plugins/{id}/commands/{cmd}`, `/api/v1/dashboard/stream`. |

### Optional Bundled Plugins (`ENABLED_PLUGINS`)
Bật/tắt linh hoạt trong `.env` (ví dụ `ENABLED_PLUGINS=pr_review,email_smtp` hoặc `ENABLED_PLUGINS=none`):

1. **`pr_review` (PR Review Automation):** Pre-flight kiểm tra trạng thái `OPEN` qua `githubpr`, tùy chọn `git worktree`, chạy Coding Agent CLI theo prompt mẫu, và reply kết quả qua Mezon.
2. **`email_smtp` (Native Go Email Engine):** Thuần Go (`go-imap/v2` `Peek: true`, `go-message` MIME), rule prefilter zero-token, JSON cache, Jev / OpenAI-compatible classifier, fast-path đẩy thẻ duyệt trước khi gọi Agent soạn draft, và tự đăng ký thêm action `archive` / `spam` vào Inbox.
3. **`slack_watcher` (Slack Thread Watcher):** Polling `conversations.history` và trả lời thread qua `chat.postMessage` sau khi được duyệt.

---

## Web Dashboard (React 19 + Dark Ops)

Giao diện xây dựng bằng **React 19 + TypeScript + Vite 6 + Tailwind CSS v4 + Zustand**, dùng bộ CSS variables `--mz-*` từ [`design-system/tokens.css`](design-system/tokens.css), build vào [`internal/dashboard/dist/`](internal/dashboard/dist) và nhúng thẳng vào binary Go (`//go:embed dist`).

| Màn hình | Chức năng chính |
| --- | --- |
| **Overview** | Health telemetry toàn cục, trạng thái Core Connectors & Plugins đang bật, hàng chờ duyệt và luồng xử lý gần đây |
| **Inbox (Approvals)** | Hiển thị thống nhất mọi thẻ duyệt theo metadata + nút thao tác do backend/plugin cấp; chỉnh sửa `draft_content` trước khi gửi |
| **Event Stream** | Dòng sự kiện `EventBus` thời gian thực qua SSE (`/api/v1/dashboard/stream`) kèm correlation context |
| **Jobs & Blazo Traces** | Danh sách job đang chạy và waterfall trace đọc từ Blazo OTLP |
| **Auto Rules** | Nhóm động các rule từ những plugin đang bật (`PUT /api/v1/events/rules`) |
| **Kết nối & Plugins** | Chia nhóm **Core Platform** vs **Plugins & Extensions**, tự render form cấu hình từ `config_schema` và nút lệnh từ `commands` |

> **Phím tắt nhanh:** Nhấn `⌘K` (hoặc `Ctrl+K`) ở bất kỳ màn hình nào để mở **Command Palette**, truy cập Quick Actions động từ mọi plugin đang bật hoặc mở hộp thoại **Test Webhook**.

---

## Bắt đầu nhanh (Quick Start)

### Yêu cầu hệ thống
- **Go `1.26+`**
- **Node.js `20+` & `pnpm`** *(chỉ cần khi chỉnh sửa mã nguồn frontend trong `web/`)*
- Một Coding Agent CLI tuỳ chọn bạn đang dùng: **`claude`**, **`codex`**, **`pi`**, **`agy`**, … *(nếu chạy pipeline dùng agent)*
- **Tuỳ chọn:** `gh` CLI (cho `pr_review`), tài khoản IMAP/SMTP (cho `email_smtp`), Slack Bot Token (cho `slack_watcher`), Mezon Desktop MCP (`:3179`)

### 1. Cấu hình môi trường

```bash
cp .env.example .env
chmod 600 .env
# Chọn plugin cần dùng: ví dụ ENABLED_PLUGINS=none hoặc pr_review,email_smtp
# Cấu hình AGENT_BIN=claude (hoặc codex / pi / agy) cùng MEZON_*
```

### 2. Lệnh phát triển & vận hành (`Makefile`)

| Lệnh | Mục đích |
| --- | --- |
| `make version` | In `CoreVersion` & `PluginAPIVersion` đang cấu hình |
| `make dev-web` | Chạy Vite dev server (`web/`) với HMR khi sửa React UI |
| `make build-web` | Chạy `tsc --noEmit` và build bundle vào `internal/dashboard/dist/` |
| `make build` | Chạy `build-web` và biên dịch binary Go (`./mework`) |
| `make test` | Chạy `build-web` và toàn bộ Go tests với `-race` |
| `make restart` | Build lại full binary và khởi động lại `systemd --user` service |

### 3. Chạy thử trực tiếp

```bash
go test -race -count=1 ./...
go run ./cmd/daemon
```

Mở trình duyệt tại **`http://localhost:8080`** (hoặc **`http://localhost:8080/dashboard`**).

<details>
<summary>Cài đặt chạy nền bằng systemd --user (Linux)</summary>

```ini
# ~/.config/systemd/user/mework.service
[Unit]
Description=Mework Pipeline Runner
After=network-online.target

[Service]
Type=simple
WorkingDirectory=/home/<user>/src/mework
ExecStart=/home/<user>/src/mework/mework
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
```

```bash
make build
systemctl --user daemon-reload
systemctl --user enable --now mework.service
systemctl --user status mework.service --no-pager -l
```

</details>

---

## Fork, Tự xây Plugin & Nâng cấp Core

`mework` được thiết kế để bạn **fork về làm trợ lý cá nhân riêng**, thoải mái viết thêm connector/pipeline trong `extensions/` và cá nhân hoá `skills/` mà vẫn **nâng cấp Core sạch sẽ** theo từng release tag.

### 1. Fork & giữ kết nối `upstream`

```bash
git clone https://github.com/<your-username>/mework.git
cd mework
git remote add upstream <upstream-repo-url>
git checkout -b my-assistant
```

### 2. Viết Plugin / Pipeline mới trong `extensions/` (không sửa Core)

Đặt mã mở rộng trong **`extensions/<tên-plugin>/`** và đăng ký tại **`extensions/register.go`** qua `extensions.RegisterAll(ctx)`:
- Khai báo `ConfigSchema` & `Commands` trong `PluginManifest` → Dashboard tự sinh form cấu hình (lưu vào `plugins.<id>`) và nút lệnh tức thì.
- Đăng ký rules vào `ctx.EventBus.RegisterRules(...)`, pipeline vào `ctx.Dispatcher.RegisterPipeline(...)`, và custom approval actions vào `ctx.RegisterApprovalAction(...)`.

> Xem ví dụ code đầy đủ tại [`extensions/README.md`](extensions/README.md) và [`docs/plugins-and-skills.md`](docs/plugins-and-skills.md).

### 3. Quy ước đánh version Core & kiểm tra phiên bản

- [`VERSION`](VERSION) & `core.CoreVersion` ([`internal/core/version.go`](internal/core/version.go)) theo chuẩn **Semantic Versioning (`MAJOR.MINOR.PATCH`)**; xem chi tiết tại [`CHANGELOG.md`](CHANGELOG.md).
- `core.PluginAPIVersion` (`v1`) giữ hợp đồng ổn định cho `extensions/`.

```bash
make version
./mework --version
curl -s http://localhost:8080/api/v1/version
```

### 4. Nâng cấp Core từ upstream release tag

```bash
git fetch upstream --tags
git diff v0.1.0..v0.2.0 -- CHANGELOG.md VERSION internal/core/
git merge v0.2.0
make test && make restart
```

---

## Starter Personal Skills Pack

Thư mục [`skills/`](skills/README.md) cung cấp bộ `SKILL.md` theo chuẩn mở Agent Skills, tương thích mọi Coding Agent (Claude Code, Codex, OpenCode, Pi, Antigravity CLI, …):

```bash
# Cài trực tiếp vào .agents/skills/ trong workspace mục tiêu (agent-agnostic)
mkdir -p .agents/skills
ln -sfn "$(pwd)/skills/pr-review"    .agents/skills/pr-review
ln -sfn "$(pwd)/skills/email-triage" .agents/skills/email-triage
ln -sfn "$(pwd)/skills/daily-brief"  .agents/skills/daily-brief
```

> Xem thêm cách trỏ vào thư mục skills toàn cục của agent bạn đang dùng tại [`skills/README.md`](skills/README.md).

---

## Cấu trúc dự án

```text
mework/
├── VERSION                     # Semantic Version của Core
├── CHANGELOG.md                # Lịch sử thay đổi Core & Plugin API
├── Makefile                    # Lệnh version, dev-web, build-web, build, test, restart
├── .env.example                # Mẫu cấu hình Core & Optional Bundled Plugins
├── cmd/
│   ├── daemon/                 # Entry point (--version, bundled plugins, extensions.RegisterAll)
│   └── ux-smoke/               # Smoke test kiểm tra API & dashboard flows
├── extensions/                 # Thư mục mở rộng an toàn cho forkers (Plugin API v1)
│   ├── README.md               # Hướng dẫn viết plugin & nâng cấp Core không xung đột
│   └── register.go             # Hook RegisterAll(ctx)
├── design-system/              # Nguồn gốc tokens.css (--mz-*)
├── docs/
│   ├── diagrams/               # Sơ đồ SVG dual-theme (light/dark) & JSON source (Archify)
│   ├── architecture.md         # Kiến trúc Core Platform vs Optional Plugins
│   ├── configuration.md        # Biến môi trường, REST APIs & vận hành
│   └── plugins-and-skills.md   # Hướng dẫn ConfigSchema, Commands & Personal Skills
├── internal/
│   ├── agent/                  # Unified Agent Runner (claude / codex / pi / agy / ...)
│   ├── approval/               # Generic Approval Store & ActionButton state machine (409 Lock)
│   ├── config/                 # Core settings + dynamic plugins map + legacy migration
│   ├── core/                   # Plugin/Node kernel, version metadata, registry & 5 Core Manifests
│   ├── dashboard/              # //go:embed dist phục vụ React 19 UI
│   ├── egress/                 # Thông báo console / webhook / CLI
│   ├── email/                  # [Plugin email_smtp] Native Go IMAP/SMTP, MIME & Classifier
│   ├── engine/                 # Dispatcher worker pool, idempotency & git worktree
│   ├── eventbus/               # Plugin-extensible EventBus, CorrelationContext & Rules
│   ├── githubpr/               # [Plugin pr_review] Pre-flight kiểm tra trạng thái PR
│   ├── ingress/                # HTTP router, generic /actions & /commands APIs, SSE stream
│   ├── mezonbot/               # Shadow Bot, Assistant Bot SDK, DM cards & MCP client
│   ├── pipelines/              # Bundled pipelines (pr_review, email_triage)
│   ├── plugins/                # Gắn kết các bundled plugins theo ENABLED_PLUGINS
│   ├── slackwatch/             # [Plugin slack_watcher] Slack polling & thread reply
│   └── telemetry/              # Shared Blazo OTLP client & multi-CLI stream codecs
├── scripts/
│   └── sync_design_tokens.sh   # Đồng bộ CSS tokens sang React UI
├── skills/                     # Starter Personal Skills Pack (agent-agnostic SKILL.md)
└── web/                        # Frontend React 19 + TypeScript + Vite 6 + Tailwind v4 + Zustand
```

---

## Tài liệu chi tiết

- [Kiến trúc hệ thống & Luồng xử lý (`docs/architecture.md`)](docs/architecture.md)
- [Plugin Kernel, Fork Extensions & Personal Skills (`docs/plugins-and-skills.md`)](docs/plugins-and-skills.md)
- [Hướng dẫn viết Extension riêng (`extensions/README.md`)](extensions/README.md)
- [Biến môi trường, HTTP Endpoints & Vận hành (`docs/configuration.md`)](docs/configuration.md)
- [Starter Personal Skills Pack (`skills/README.md`)](skills/README.md)
- [Changelog & Quy ước Core Versioning (`CHANGELOG.md`)](CHANGELOG.md)

<p>
  <sub>Các sơ đồ kiến trúc SVG trong <code>docs/diagrams/</code> được tạo từ file nguồn JSON trong <code>docs/diagrams/src/</code> bằng <a href="https://github.com/tt-a1i/archify">Archify</a>.</sub>
</p>
