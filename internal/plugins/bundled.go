package plugins

import (
	"context"
	"fmt"
	"log"
	"strings"

	"mework/internal/config"
	"mework/internal/core"
	"mework/internal/email"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/mezonbot"
	"mework/internal/pipelines"
	"mework/internal/slackwatch"
	"mework/internal/telemetry"
)

// BundledRuntime holds optional bundled plugin ingestor handles created during startup.
type BundledRuntime struct {
	EmailIngestor *email.Ingestor
	SlackIngestor *slackwatch.Ingestor
}

// Stop gracefully stops any active bundled plugin background workers.
func (b *BundledRuntime) Stop() {
	if b == nil {
		return
	}
	if b.EmailIngestor != nil {
		b.EmailIngestor.Stop()
	}
	if b.SlackIngestor != nil {
		b.SlackIngestor.Stop()
	}
}

// BundledOptions provides core runtime dependencies needed to wire enabled bundled plugins.
type BundledOptions struct {
	Config       *config.Config
	Registry     *core.Registry
	Dispatcher   *engine.Dispatcher
	Store        *engine.Store
	Worktrees    *engine.WorktreeManager
	Telemetry    *telemetry.Client
	EventBus     *eventbus.Bus
	MezonService func() *mezonbot.Service
}

// RegisterBundled initializes and registers only the bundled plugins enabled in Config
// (`ENABLED_PLUGINS`). Users running minimal core setups (e.g. `ENABLED_PLUGINS=none`)
// will see zero bundled domain rules, ingestors, or UI cards.
func RegisterBundled(opts BundledOptions) (*BundledRuntime, error) {
	rt := &BundledRuntime{}
	if opts.Config == nil || opts.Registry == nil {
		return rt, nil
	}
	bus := opts.EventBus
	if bus == nil {
		bus = eventbus.Default()
	}

	if opts.Config.IsPluginEnabled("pr_review") {
		if err := opts.Registry.RegisterManifest(PRReviewManifest()); err != nil {
			log.Printf("[Plugins] Register pr_review warning: %v", err)
		}
		if opts.Dispatcher != nil && opts.Worktrees != nil {
			opts.Dispatcher.RegisterPipeline(pipelines.NewPRReviewPipeline(opts.Config, opts.Worktrees).WithTelemetry(opts.Telemetry))
		}
		bus.RegisterCorrelationResolver("pr_review", prCorrelationResolver)
		bus.RegisterRules(prReviewRules()...)
	}

	if opts.Config.IsPluginEnabled("email_smtp") {
		if err := opts.Registry.RegisterManifest(EmailManifest()); err != nil {
			log.Printf("[Plugins] Register email_smtp warning: %v", err)
		}
		var emailIng *email.Ingestor
		if opts.Dispatcher != nil && opts.Store != nil {
			emailIng = email.NewIngestor(opts.Config, opts.Dispatcher, opts.Store).WithTelemetry(opts.Telemetry)
			rt.EmailIngestor = emailIng
			opts.Dispatcher.RegisterPipeline(pipelines.NewEmailTriagePipeline(opts.Config).WithTelemetry(opts.Telemetry).WithEmailIngestor(emailIng))
		}
		bus.RegisterCorrelationResolver("email_triage", emailCorrelationResolver)
		bus.RegisterRules(emailRules()...)

		opts.Registry.RegisterCommand("email_smtp", func(ctx context.Context, cmd string, params map[string]any) (any, error) {
			if rt.EmailIngestor == nil {
				return nil, fmt.Errorf("email ingestor not initialized")
			}
			limit := intParam(params, "limit", 0)
			noCache, _ := params["no_cache"].(bool)
			switch cmd {
			case "sync", "sync_deep":
				if cmd == "sync_deep" && limit == 0 {
					limit = 100
				}
				return rt.EmailIngestor.SyncAndIngestWithOptions(ctx, limit, noCache)
			default:
				return nil, fmt.Errorf("unknown email_smtp command %q", cmd)
			}
		})
	}

	if opts.Config.IsPluginEnabled("slack_watcher") {
		if err := opts.Registry.RegisterManifest(SlackManifest()); err != nil {
			log.Printf("[Plugins] Register slack_watcher warning: %v", err)
		}
		if opts.Config != nil {
			slackIng := slackwatch.NewIngestor(opts.Config, func(msg slackwatch.IncomingMessage) {
				if opts.MezonService != nil {
					if svc := opts.MezonService(); svc != nil {
						svc.NotifySlackMessage(msg)
					}
				}
			})
			rt.SlackIngestor = slackIng
		}
		bus.RegisterCorrelationResolver("slack_message", slackCorrelationResolver)
		bus.RegisterRules(slackRules()...)

		opts.Registry.RegisterCommand("slack_watcher", func(ctx context.Context, cmd string, params map[string]any) (any, error) {
			if rt.SlackIngestor == nil {
				return nil, fmt.Errorf("slack ingestor not initialized")
			}
			limit := intParam(params, "limit", 25)
			baselineIfEmpty, _ := params["baseline_if_empty"].(bool)
			switch cmd {
			case "sync":
				return rt.SlackIngestor.SyncNow(ctx, limit, baselineIfEmpty)
			default:
				return nil, fmt.Errorf("unknown slack_watcher command %q", cmd)
			}
		})
	}

	return rt, nil
}

// AttachMezonService binds optional bundled ingestors and plugin-specific approval actions
// onto Mezon Service once it is constructed.
func AttachMezonService(cfg *config.Config, svc *mezonbot.Service, rt *BundledRuntime) {
	if svc == nil || cfg == nil {
		return
	}
	if rt != nil && rt.EmailIngestor != nil {
		svc.WithEmailIngestor(rt.EmailIngestor)
	}
	if cfg.IsPluginEnabled("email_smtp") {
		svc.RegisterApprovalAction("archive", svc.ArchiveJob)
		svc.RegisterApprovalAction("spam", svc.MarkSpamJob)
	}
	if rt != nil && rt.SlackIngestor != nil {
		svc.WithSlackIngestor(rt.SlackIngestor)
	}
}

// StartIngestors starts any initialized optional bundled background pollers.
func (b *BundledRuntime) StartIngestors() {
	if b == nil {
		return
	}
	if b.EmailIngestor != nil {
		b.EmailIngestor.Start()
	}
	if b.SlackIngestor != nil {
		b.SlackIngestor.Start()
	}
}

// PRReviewManifest describes the optional PR Review workflow plugin.
func PRReviewManifest() core.PluginManifest {
	return core.PluginManifest{
		ID:       "pr_review",
		Name:     "PR Review Automation",
		Tier:     "plugin",
		Category: "hybrid",
		Icon:     "gitPullRequest",
		Subtitle: "Tự động review GitHub / GitLab / Azure / Bitbucket PR qua Coding Agent & reply qua Mezon",
		Triggers: []core.TriggerSpec{
			{
				Name:        "shadow_bot.onMessage",
				Description: "Phát hiện link PR trong tin nhắn Mezon (*review hoặc @mention).",
				Params:      "Payload: { project, repo_path, pr_number, pr_url }",
			},
		},
		Executes: []core.ActionSpec{
			{
				Name:        "pr_review.runAgent",
				Description: "Chạy Coding Agent CLI review PR trong repository local.",
				Params:      "Reads: { pr_url, repo_path } -> Emits agent_runner.onProcessCompleted",
			},
		},
		ConfigSchema: []core.ConfigField{
			{
				Key:         "pr_review_prompt",
				Label:       "PR Review Prompt Template",
				Type:        "textarea",
				Default:     config.DefaultPRReviewPrompt,
				Placeholder: "/pr-review {{pr_url}}",
				Section:     "Prompt & Templates",
			},
			{
				Key:         "pr_reply_template",
				Label:       "Mezon Reply Template",
				Type:        "textarea",
				Default:     config.DefaultPRReplyTemplate,
				Placeholder: "PR này đã được review, kết quả:\n{{result}}",
				Section:     "Prompt & Templates",
			},
			{
				Key:         "pr_command_template",
				Label:       "Command Display Template",
				Type:        "string",
				Default:     config.DefaultPRCommandTemplate,
				Placeholder: `{{agent_bin}} -p "/pr-review {{pr_url}}"`,
				Section:     "Execution",
			},
			{
				Key:         "pr_check_interval",
				Label:       "PR Status Poll Interval",
				Type:        "duration",
				Default:     "30s",
				Placeholder: "30s",
				Section:     "Execution",
			},
			{
				Key:         "github_username",
				Label:       "GitHub Username",
				Type:        "string",
				Placeholder: "octocat",
				Section:     "Repository Mapping",
				Description: "Dùng để bỏ qua PR do chính bạn mở hoặc nhận diện review request.",
			},
			{
				Key:         "repos_base_dir",
				Label:       "Repositories Base Directory",
				Type:        "string",
				Placeholder: "/home/user/src",
				Section:     "Repository Mapping",
			},
			{
				Key:         "repo_map",
				Label:       "Repo Map (key=path, CSV)",
				Type:        "csv",
				Placeholder: "demo-app=/path/to/demo-app",
				Section:     "Repository Mapping",
			},
			{
				Key:         "channel_repo_map",
				Label:       "Channel → Repo Map (channel_id=repo, CSV)",
				Type:        "csv",
				Placeholder: "1000000000000000020=demo-app",
				Section:     "Repository Mapping",
			},
		},
	}
}

// EmailManifest describes the optional Native Go IMAP/SMTP Email Engine plugin.
func EmailManifest() core.PluginManifest {
	return core.PluginManifest{
		ID:       "email_smtp",
		Name:     "Email IMAP / SMTP",
		Tier:     "plugin",
		Category: "hybrid",
		Icon:     "mail",
		Subtitle: "Quét hộp thư định kỳ bằng native Go IMAP, phân loại AI và gửi phản hồi SMTP",
		Triggers: []core.TriggerSpec{
			{
				Name:        "email_smtp.onEmailReceived",
				Description: "Phát khi có email mới thuộc nhóm quan trọng theo cấu hình.",
				Params:      "Creates: { email_id, subject, from_display, reply_to, category }",
			},
			{
				Name:        "email_smtp.onDraftCreated",
				Description: "Phát sau khi đã đọc toàn bộ nội dung email và sinh xong bản nháp trả lời.",
				Params:      "Writes: { email_summary, email_draft_reply }",
			},
		},
		Executes: []core.ActionSpec{
			{
				Name:        "email_smtp.createDraftMail",
				Description: "Đọc body qua IMAP và dùng Agent sinh bản nháp trả lời.",
				Params:      "IMAP read <id> -> AI Draft -> Emits email_smtp.onDraftCreated",
			},
			{
				Name:        "email_smtp.sendEmail",
				Description: "Gửi email trả lời qua SMTP.",
				Params:      "Reads: { reply_to, subject, email_draft_reply }",
			},
			{
				Name:        "email_smtp.archiveEmail",
				Description: "Lưu trữ email vào thư mục Archive.",
				Params:      "Reads: { email_id }",
			},
		},
		ConfigSchema: []core.ConfigField{
			{
				Key:     "email_enabled",
				Label:   "Bật Email Polling Engine",
				Type:    "bool",
				Default: true,
				Section: "Polling & Account",
			},
			{
				Key:         "email_account",
				Label:       "Active Email Account ID",
				Type:        "string",
				Placeholder: "you@example.com",
				Section:     "Polling & Account",
			},
			{
				Key:         "email_mailbox",
				Label:       "IMAP Mailbox",
				Type:        "string",
				Default:     "inbox",
				Placeholder: "inbox",
				Section:     "Polling & Account",
			},
			{
				Key:         "email_poll_interval",
				Label:       "Poll Interval",
				Type:        "duration",
				Default:     "5m0s",
				Placeholder: "5m",
				Section:     "Polling & Account",
			},
			{
				Key:     "email_scan_limit",
				Label:   "Scan Limit",
				Type:    "int",
				Default: 30,
				Section: "Polling & Account",
			},
			{
				Key:     "email_classifier_provider",
				Label:   "Classifier Provider",
				Type:    "select",
				Default: "auto",
				Section: "AI Classifier",
				Options: []core.ConfigOption{
					{Value: "auto", Label: "Auto"},
					{Value: "openai", Label: "OpenAI-compatible"},
					{Value: "jev", Label: "Jev"},
				},
			},
			{
				Key:     "email_fallback_to_openai",
				Label:   "Fallback to OpenAI-compatible",
				Type:    "bool",
				Default: true,
				Section: "AI Classifier",
			},
			{
				Key:         "email_llm_base_url",
				Label:       "LLM Base URL",
				Type:        "string",
				Placeholder: "https://api.openai.com/v1",
				Section:     "AI Classifier",
			},
			{
				Key:         "email_llm_model",
				Label:       "LLM Model",
				Type:        "string",
				Default:     "gpt-4o-mini",
				Placeholder: "gpt-4o-mini",
				Section:     "AI Classifier",
			},
			{
				Key:     "email_llm_batch_size",
				Label:   "Batch Size",
				Type:    "int",
				Default: 20,
				Section: "AI Classifier",
			},
			{
				Key:     "email_llm_concurrency",
				Label:   "Concurrency",
				Type:    "int",
				Default: 3,
				Section: "AI Classifier",
			},
			{
				Key:     "email_min_confidence",
				Label:   "Min Confidence (0-1)",
				Type:    "float",
				Default: 0.85,
				Section: "AI Classifier",
			},
			{
				Key:         "email_important_categories",
				Label:       "Important Categories (CSV)",
				Type:        "csv",
				Default:     "URGENT_CLIENT_WORK,BUSINESS_LEAD,HR_INTERNAL",
				Placeholder: "URGENT_CLIENT_WORK,BUSINESS_LEAD,HR_INTERNAL",
				Section:     "Rules & Cleanup",
			},
			{
				Key:     "email_apply_labels",
				Label:   "Apply IMAP Labels",
				Type:    "bool",
				Default: true,
				Section: "Rules & Cleanup",
			},
			{
				Key:     "email_auto_execute_cleanup",
				Label:   "Auto Execute Cleanup Actions",
				Type:    "bool",
				Default: true,
				Section: "Rules & Cleanup",
			},
			{
				Key:     "email_fix_folders",
				Label:   "Auto Fix Standard Folders",
				Type:    "bool",
				Default: false,
				Section: "Rules & Cleanup",
			},
			{
				Key:     "email_no_cache",
				Label:   "Disable Classifier Cache",
				Type:    "bool",
				Default: false,
				Section: "Rules & Cleanup",
			},
			{
				Key:     "email_instructions_file",
				Label:   "Instructions File",
				Type:    "string",
				Default: "email-instructions.md",
				Section: "Rules & Cleanup",
			},
			{
				Key:     "email_rules_file",
				Label:   "Rules File",
				Type:    "string",
				Default: "email-rules.json",
				Section: "Rules & Cleanup",
			},
			{
				Key:     "email_triage_prompt",
				Label:   "Email Draft Prompt",
				Type:    "textarea",
				Default: config.DefaultEmailTriagePrompt,
				Section: "Prompt",
			},
		},
		Commands: []core.CommandSpec{
			{
				ID:          "sync",
				Label:       "Quét Email",
				Description: "Quét inbox ngay theo scan limit cấu hình",
				Variant:     "primary",
				QuickAction: true,
				Payload:     map[string]any{"no_cache": false},
			},
			{
				ID:          "sync_deep",
				Label:       "Quét sâu 100 Email",
				Description: "Quét tối đa 100 email gần nhất",
				Variant:     "secondary",
				QuickAction: true,
				Payload:     map[string]any{"limit": 100, "no_cache": false},
			},
		},
	}
}

// SlackManifest describes the optional Slack Channel Watcher plugin.
func SlackManifest() core.PluginManifest {
	return core.PluginManifest{
		ID:       "slack_watcher",
		Name:     "Slack Channel Watcher",
		Tier:     "plugin",
		Category: "hybrid",
		Icon:     "messageSquare",
		Subtitle: "Polling Slack Web API (conversations.history) theo dõi tin nhắn mới và phản hồi qua thread",
		Triggers: []core.TriggerSpec{
			{
				Name:        "slack.onMessage",
				Description: "Phát khi có tin nhắn mới khớp bộ lọc (mention/keywords) trong các Slack channel được theo dõi.",
				Params:      "Creates: { channel_id, channel_name, thread_ts, user_id, user_name, text, permalink }",
			},
		},
		Executes: []core.ActionSpec{
			{
				Name:        "slack.replyThread",
				Description: "Gửi phản hồi vào đúng thread Slack qua chat.postMessage sau khi được duyệt.",
				Params:      "Reads: { channel_id, slack_thread_ts, draft_content }",
			},
		},
		ConfigSchema: []core.ConfigField{
			{
				Key:     "slack_enabled",
				Label:   "Bật Slack Channel Watcher",
				Type:    "bool",
				Default: false,
				Section: "Connection",
			},
			{
				Key:         "slack_token",
				Label:       "Slack Bot/User Token",
				Type:        "password",
				Secret:      true,
				Placeholder: "xoxb-...",
				Section:     "Connection",
			},
			{
				Key:         "slack_api_base_url",
				Label:       "Slack API Base URL",
				Type:        "string",
				Default:     "https://slack.com/api",
				Placeholder: "https://slack.com/api",
				Section:     "Connection",
			},
			{
				Key:         "slack_channel_ids",
				Label:       "Channel IDs (CSV)",
				Type:        "csv",
				Placeholder: "C0123456,C0987654",
				Section:     "Filtering & Polling",
			},
			{
				Key:     "slack_poll_interval",
				Label:   "Poll Interval",
				Type:    "duration",
				Default: "30s",
				Section: "Filtering & Polling",
			},
			{
				Key:     "slack_require_mention",
				Label:   "Yêu cầu @mention / keyword",
				Type:    "bool",
				Default: false,
				Section: "Filtering & Polling",
			},
			{
				Key:         "slack_watch_user_id",
				Label:       "Watch User ID",
				Type:        "string",
				Placeholder: "U0123456",
				Section:     "Filtering & Polling",
			},
			{
				Key:         "slack_keywords",
				Label:       "Keywords (CSV)",
				Type:        "csv",
				Placeholder: "urgent,deploy,review",
				Section:     "Filtering & Polling",
			},
			{
				Key:     "slack_ignore_bot_messages",
				Label:   "Bỏ qua tin nhắn của Bot",
				Type:    "bool",
				Default: true,
				Section: "Filtering & Polling",
			},
		},
		Commands: []core.CommandSpec{
			{
				ID:          "sync",
				Label:       "Quét Slack",
				Description: "Sync 25 tin nhắn gần nhất từ các Slack channels",
				Variant:     "primary",
				QuickAction: true,
				Payload:     map[string]any{"limit": 25, "baseline_if_empty": false},
			},
		},
	}
}

func prCorrelationResolver(payload map[string]any) string {
	project, _ := payload["project"].(string)
	if project == "" {
		project = "repo"
	}
	prNum := 0
	switch v := payload["pr_number"].(type) {
	case int:
		prNum = v
	case float64:
		prNum = int(v)
	}
	if prNum > 0 {
		return fmt.Sprintf("corr:pr:%s:%d", project, prNum)
	}
	return ""
}

func emailCorrelationResolver(payload map[string]any) string {
	if emailID, _ := payload["email_id"].(string); strings.TrimSpace(emailID) != "" {
		return fmt.Sprintf("corr:email:%s", strings.TrimSpace(emailID))
	}
	return ""
}

func slackCorrelationResolver(payload map[string]any) string {
	channelID, _ := payload["channel_id"].(string)
	msgID, _ := payload["message_id"].(string)
	if channelID != "" && msgID != "" {
		return fmt.Sprintf("corr:slack:%s:%s", channelID, msgID)
	}
	return ""
}

func prReviewRules() []*eventbus.EventRule {
	return []*eventbus.EventRule{
		{
			ID:             "rule_pr_1_trigger_claude",
			Name:           "Rule 1: Bắt tin nhắn PR ➔ Chạy Agent Review",
			Group:          "PR Review",
			Enabled:        true,
			SourceConn:     "mezon_shadow_bot",
			OnEvent:        "shadow_bot.onMessage",
			FilterExpr:     `clan_id == TARGET_CLAN_ID && has_pr_link == true && (mentions(owner) || is_reply_to(owner))`,
			CorrelationKey: "corr:pr:{{project}}:{{pr_number}}",
			TargetConn:     "agent_runner",
			DoAction:       "agent_runner.runProcess",
			ActionParams:   `cwd="{{ctx.repo_path}}", cmd='{{agent_bin}} -p "/pr-review {{ctx.pr_url}}"', check_interval="30s"`,
			EmitsNextEvent: "agent_runner.onProcessCompleted",
		},
		{
			ID:             "rule_pr_2_notify_dm",
			Name:           "Rule 2: Agent Review xong (sau vòng check 30s) ➔ Gửi DM báo Owner",
			Group:          "PR Review",
			Enabled:        true,
			SourceConn:     "agent_runner",
			OnEvent:        "agent_runner.onProcessCompleted",
			FilterExpr:     `ctx.flow_type == "pr_review" && exit_code == 0`,
			CorrelationKey: "{{event.correlation_id}}",
			TargetConn:     "mezon_bot",
			DoAction:       "mezon_bot.sendDMWithButtons",
			ActionParams:   `to="{{owner}}", title="Đã hoàn thành review cho PR {{ctx.pr_url}}", buttons=["reply_requester", "ignore", "rerun"]`,
			EmitsNextEvent: "mezon_bot.onButtonClick",
		},
		{
			ID:             "rule_pr_3_reply_requester",
			Name:           "Rule 3: Bấm nút [Trả lời người request] ➔ Gọi Mezon CLI Reply vào tin nhắn gốc",
			Group:          "PR Review",
			Enabled:        true,
			SourceConn:     "mezon_bot",
			OnEvent:        "mezon_bot.onButtonClick",
			FilterExpr:     `button_action == "reply_requester" && ctx.flow_type == "pr_review"`,
			CorrelationKey: "{{event.correlation_id}}",
			TargetConn:     "mezon_cli",
			DoAction:       "mezon_cli.replyToMessage",
			ActionParams:   `clan_id="{{ctx.clan_id}}", channel_id="{{ctx.channel_id}}", message_id="{{ctx.message_id}}"`,
			EmitsNextEvent: "mezon_cli.onReplySent",
		},
		{
			ID:             "rule_pr_4_rerun_claude",
			Name:           "Rule 4: Bấm nút [Làm lại] ➔ Publish lại sự kiện chạy Agent Review",
			Group:          "PR Review",
			Enabled:        true,
			SourceConn:     "mezon_bot",
			OnEvent:        "mezon_bot.onButtonClick",
			FilterExpr:     `button_action == "rerun" && ctx.flow_type == "pr_review"`,
			CorrelationKey: "{{event.correlation_id}}",
			TargetConn:     "agent_runner",
			DoAction:       "agent_runner.runProcess",
			ActionParams:   `cwd="{{ctx.repo_path}}", cmd='{{agent_bin}} -p "/pr-review {{ctx.pr_url}}"', check_interval="30s"`,
			EmitsNextEvent: "agent_runner.onProcessCompleted",
		},
		{
			ID:             "rule_pr_5_ignore",
			Name:           "Rule 5: Bấm nút [Ignore] ➔ Đóng Context, không gửi phản hồi",
			Group:          "PR Review",
			Enabled:        true,
			SourceConn:     "mezon_bot",
			OnEvent:        "mezon_bot.onButtonClick",
			FilterExpr:     `button_action == "ignore"`,
			CorrelationKey: "{{event.correlation_id}}",
			TargetConn:     "context_store",
			DoAction:       "context.markIgnored",
			ActionParams:   `state="IGNORED"`,
		},
	}
}

func emailRules() []*eventbus.EventRule {
	return []*eventbus.EventRule{
		{
			ID:             "rule_mail_1_on_received",
			Name:           "Rule 1: Phát hiện Email quan trọng qua IMAP ➔ Phân loại (Không tự chạy Agent)",
			Group:          "Email Triage",
			Enabled:        true,
			SourceConn:     "email_smtp",
			OnEvent:        "email_smtp.onEmailReceived",
			FilterExpr:     `category in ["URGENT_CLIENT_WORK", "BUSINESS_LEAD", "HR_INTERNAL"]`,
			CorrelationKey: "corr:email:{{email_id}}",
			TargetConn:     "email_smtp",
			DoAction:       "email_smtp.classifyOnly",
			ActionParams:   `account="{{email_account}}", spawn_agent=false`,
			EmitsNextEvent: "email_smtp.onDraftCreated",
		},
		{
			ID:             "rule_mail_2_notify_and_send",
			Name:           "Rule 2: Báo DM Email mới / Bấm nút [Tạo Draft Reply] mới gọi Agent",
			Group:          "Email Triage",
			Enabled:        true,
			SourceConn:     "email_smtp",
			OnEvent:        "email_smtp.onDraftCreated",
			FilterExpr:     `ctx.flow_type == "email_triage"`,
			CorrelationKey: "{{event.correlation_id}}",
			TargetConn:     "mezon_bot",
			DoAction:       "mezon_bot.sendDMWithButtons",
			ActionParams:   `to="{{owner}}", buttons=["create_draft_agent", "send_email", "archive_email", "ignore"]`,
		},
	}
}

func slackRules() []*eventbus.EventRule {
	return []*eventbus.EventRule{
		{
			ID:             "rule_slack_1_on_message",
			Name:           "Rule 1: Phát hiện tin nhắn Slack mới trong Channel ➔ Đưa vào Inbox & Stream",
			Group:          "Slack Watcher",
			Enabled:        true,
			SourceConn:     "slack_watcher",
			OnEvent:        "slack.onMessage",
			FilterExpr:     `channel_id in SLACK_CHANNEL_IDS && (!require_mention || matches_mention_or_keyword)`,
			CorrelationKey: "corr:slack:{{channel_id}}:{{ts}}",
			TargetConn:     "approval_inbox",
			DoAction:       "approval_inbox.enqueue",
			ActionParams:   `source="slack_watcher", flow_type="slack_message"`,
			EmitsNextEvent: "slack.onReplySent",
		},
		{
			ID:             "rule_slack_2_reply_thread",
			Name:           "Rule 2: Duyệt gửi phản hồi Slack ➔ Reply vào Thread trên Slack",
			Group:          "Slack Watcher",
			Enabled:        true,
			SourceConn:     "approval_inbox",
			OnEvent:        "approval.onSlackApprove",
			FilterExpr:     `pipeline_name == "slack_message"`,
			CorrelationKey: "{{event.correlation_id}}",
			TargetConn:     "slack_watcher",
			DoAction:       "slack_watcher.postThreadReply",
			ActionParams:   `channel="{{ctx.channel_id}}", thread_ts="{{ctx.slack_thread_ts}}"`,
		},
	}
}

func intParam(params map[string]any, key string, fallback int) int {
	if params == nil {
		return fallback
	}
	switch v := params[key].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return fallback
}
