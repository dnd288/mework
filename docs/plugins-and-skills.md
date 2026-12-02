# Hướng dẫn Plugin Kernel & Personal Skills

Tài liệu này mô tả hợp đồng mở rộng trong `internal/core` (Plugin API `v1`) và cách viết plugin/skill cá nhân hoá cho **Mework**.

---

## 1. Kiến trúc Plugin Manifest & Schema-Driven UI (`internal/core`)

Mọi Core Connector và Extension Plugin đều được mô tả bằng `PluginManifest` trong `internal/core/types.go`:

```go
type PluginManifest struct {
    ID           string        `json:"id"`
    Name         string        `json:"name"`
    Tier         string        `json:"tier,omitempty"` // "core" | "plugin"
    Category     string        `json:"category"`       // mezon_core | trigger | hybrid | action
    Icon         string        `json:"icon"`
    Subtitle     string        `json:"subtitle"`
    Triggers     []TriggerSpec `json:"triggers"`
    Executes     []ActionSpec  `json:"executes"`
    ConfigSchema []ConfigField `json:"config_schema,omitempty"`
    Commands     []CommandSpec `json:"commands,omitempty"`
}
```

### Registry & Runtime Catalog (`GET /api/v1/catalog`)
- Tại `cmd/daemon/main.go`, `core.CoreManifests()` nạp **5 Core Connectors** (`mezon_shadow_bot`, `mezon_bot`, `mezon_cli`, `agent_runner`, `webhook`).
- Các bundled plugins (`pr_review`, `email_smtp`, `slack_watcher`) được nạp có điều kiện thông qua `internal/plugins.RegisterBundled(...)` dựa vào `ENABLED_PLUGINS`.
- Custom plugins do người dùng viết được nạp qua `extensions.RegisterAll(ctx)`.
- Frontend (`web/src/features/connectors/ConnectorsPage.tsx`) đọc `GET /api/v1/catalog` để **tự động dựng form cấu hình** theo `config_schema`, nút lệnh theo `commands` và Quick Actions theo `quick_action: true`.

---

## 2. Quy trình thêm Connector, Pipeline & Approval Actions (`extensions/`)

Để nâng cấp Core (`git merge vX.Y.Z`) không xung đột, hãy giữ toàn bộ mã tuỳ biến trong **`extensions/<tên-plugin>/`**:

1. **Định nghĩa Manifest (`Tier: "plugin"`)** với `ConfigSchema` (`string`, `password`/`secret`, `bool`, `int`, `float`, `duration`, `textarea`, `select`, `csv`) và `Commands`.
2. **Implement `engine.Pipeline`**: `Name()` và `Execute(ctx, payload)`.
3. **Đăng ký trong `extensions/register.go`**:
   - `ctx.Registry.RegisterManifest(...)` & `ctx.Registry.RegisterCommand(...)`
   - `ctx.Dispatcher.RegisterPipeline(...)`
   - `ctx.EventBus.RegisterRules(...)` & `ctx.EventBus.RegisterCorrelationResolver(...)`
   - `ctx.RegisterApprovalAction(actionID, fn)` nếu plugin cần thêm nút duyệt riêng (ngoài `approve`, `rework`, `dismiss` mặc định của Core).

Xem ví dụ code đầy đủ tại [`extensions/README.md`](../extensions/README.md).

---

## 3. Kết hợp `skills/` cho mọi Coding Agent

Bộ skill mẫu trong [`skills/`](../skills/README.md) sử dụng định dạng mở `SKILL.md` không phụ thuộc một công cụ cụ thể nào (chạy tốt trên Claude Code, Codex, OpenCode, Pi, Antigravity CLI, …):

- Cài đặt qua `.agents/skills/` trong repository hoặc thư mục skills cá nhân của Coding Agent bạn dùng.
- Pipeline đọc output theo hợp đồng marker (`===...===`) và luôn đi qua tầng `internal/approval` trước khi thực thi ra ngoài.
