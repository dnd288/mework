# Custom Extensions (`extensions/`)

Thư mục này dành cho các **plugin / connector / pipeline tự viết riêng** khi bạn fork `mework` để cá nhân hoá cho nhu cầu của mình.

Việc giữ mã mở rộng bên trong `extensions/` (thay vì sửa trực tiếp `internal/core/`, `internal/plugins/`, `internal/engine/`) giúp bạn **`git merge vX.Y.Z`** khi Core ra bản nâng cấp mới mà hầu như không gặp merge conflict.

---

## Ví dụ thêm một Plugin / Pipeline tuỳ biến (Plugin API `v1`)

Khi bạn khai báo **`ConfigSchema`**, **`Commands`**, **`EventRules`** và **`ApprovalActions`**:
- Tab **Kết nối & Plugins** trên React Dashboard tự động render form cấu hình (lưu vào `plugins.<id>` trong `workflow-settings.json`) và các nút lệnh mà **không cần viết dòng code React nào**.
- Nếu `Commands` đặt `QuickAction: true`, nút bấm tự xuất hiện ở Sidebar và Command Palette (`⌘K`).
- Tab **Luật tự động** tự nhóm rules theo `Group`.

1. Tạo package con, ví dụ `extensions/jira/pipeline.go`:

```go
package jira

import (
	"context"
	"fmt"

	"mework/internal/core"
	"mework/internal/eventbus"
)

func Manifest() core.PluginManifest {
	return core.PluginManifest{
		ID:       "jira_triage",
		Name:     "Jira Issue Triage",
		Tier:     "plugin",
		Category: "hybrid",
		Icon:     "globe",
		Subtitle: "Phân tích ticket Jira qua Coding Agent CLI",
		Triggers: []core.TriggerSpec{
			{Name: "jira.onTicketWebhook", Description: "Nhận payload webhook từ Jira"},
		},
		Executes: []core.ActionSpec{
			{Name: "jira.summarize", Description: "Tạo bản tóm tắt & đề xuất xử lý"},
		},
		ConfigSchema: []core.ConfigField{
			{Key: "jira_base_url", Label: "Jira Base URL", Type: "string", Section: "Connection", Placeholder: "https://your-domain.atlassian.net"},
			{Key: "jira_api_token", Label: "API Token", Type: "password", Secret: true, Section: "Connection"},
		},
		Commands: []core.CommandSpec{
			{ID: "sync", Label: "Sync Jira", Variant: "primary", QuickAction: true},
		},
	}
}

func Rules() []*eventbus.EventRule {
	return []*eventbus.EventRule{
		{
			ID:         "rule_jira_webhook",
			Name:       "Jira Webhook -> Summarize",
			Group:      "Jira Triage",
			Enabled:    true,
			SourceConn: "webhook",
			OnEvent:    "webhook.onReceived",
			TargetConn: "jira_triage",
			DoAction:   "jira.summarize",
		},
	}
}

type Pipeline struct{}

func NewPipeline() *Pipeline { return &Pipeline{} }

func (p *Pipeline) Name() string { return "jira_triage" }

func (p *Pipeline) Execute(_ context.Context, payload map[string]any) (string, error) {
	issueKey, _ := payload["issue_key"].(string)
	if issueKey == "" {
		issueKey = "UNKNOWN"
	}
	return fmt.Sprintf("Reviewed Jira issue %s", issueKey), nil
}
```

2. Đăng ký vào [`extensions/register.go`](register.go):

```go
package extensions

import (
	"context"
	"mework/extensions/jira"
)

func RegisterAll(ctx Context) error {
	if err := ctx.Registry.RegisterManifest(jira.Manifest()); err != nil {
		return err
	}
	ctx.Registry.RegisterCommand("jira_triage", func(_ context.Context, cmd string, _ map[string]any) (any, error) {
		return map[string]string{"status": "synced", "cmd": cmd}, nil
	})
	ctx.Dispatcher.RegisterPipeline(jira.NewPipeline())
	if ctx.EventBus != nil {
		ctx.EventBus.RegisterRules(jira.Rules()...)
	}
	return nil
}
```

3. Build & kiểm tra:

```bash
make test && make build
./mework --version
curl -s http://localhost:8080/api/v1/catalog | jq .
```

Gửi webhook thử tới pipeline mới qua `POST /api/v1/webhook` với `"pipeline": "jira_triage"`.
