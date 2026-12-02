package core

// CoreManifests returns the 5 built-in Mezon-first Core connectors exposed by the daemon.
// Optional domain workflows (e.g., PR Review, Email IMAP/SMTP, Slack Watcher) live outside core
// and register their own manifests, rules, config schemas, and commands when enabled.
func CoreManifests() []PluginManifest {
	return []PluginManifest{
		{
			ID:       "mezon_shadow_bot",
			Name:     "Shadow Bot",
			Tier:     "core",
			Category: "mezon_core",
			Icon:     "eye",
			Subtitle: "Lắng nghe tin nhắn Mezon realtime qua WebSocket / MCP bridge",
			Triggers: []TriggerSpec{
				{
					Name:        "shadow_bot.onMessage",
					Description: "Phát khi có tin nhắn mới trong Clan/Channel chỉ định gửi tới owner.",
					Params:      "Payload: { clan_id, channel_id, message_id, sender_name, text }",
				},
				{
					Name:        "shadow_bot.onCommand",
					Description: "Phát khi phát hiện lệnh nhanh trong chat gửi tới Shadow Bot.",
					Params:      "Payload: { command, args, channel_id }",
				},
			},
			Executes: []ActionSpec{},
			ConfigSchema: []ConfigField{
				{
					Key:     "shadow_bot_enabled",
					Label:   "Bật Shadow Bot listener",
					Type:    "bool",
					Default: true,
					Section: "Kết nối Gateway",
				},
				{
					Key:         "mezon_host",
					Label:       "Mezon Host",
					Type:        "string",
					Default:     "gw.mezon.ai",
					Placeholder: "gw.mezon.ai",
					Section:     "Kết nối Gateway",
				},
				{
					Key:         "mezon_port",
					Label:       "Mezon Port",
					Type:        "string",
					Default:     "443",
					Placeholder: "443",
					Section:     "Kết nối Gateway",
				},
				{
					Key:     "mezon_use_ssl",
					Label:   "Sử dụng SSL / TLS",
					Type:    "bool",
					Default: true,
					Section: "Kết nối Gateway",
				},
				{
					Key:         "mezon_shadow_bot_id",
					Label:       "Shadow Bot ID",
					Type:        "string",
					Placeholder: "1000000000000000001",
					Section:     "Xác thực & Định danh",
				},
				{
					Key:         "mezon_shadow_bot_token",
					Label:       "Shadow Bot Token",
					Type:        "password",
					Secret:      true,
					Placeholder: "Nhập token mới để cập nhật",
					Section:     "Xác thực & Định danh",
				},
				{
					Key:         "mezon_owner_id",
					Label:       "Owner User ID",
					Type:        "string",
					Placeholder: "1000000000000000000",
					Section:     "Phạm vi lọc",
				},
				{
					Key:         "mezon_owner_username",
					Label:       "Owner Username",
					Type:        "string",
					Placeholder: "owner",
					Section:     "Phạm vi lọc",
				},
				{
					Key:     "mezon_require_mention",
					Label:   "Yêu cầu @mention hoặc reply tới Owner",
					Type:    "bool",
					Default: true,
					Section: "Phạm vi lọc",
				},
				{
					Key:         "mezon_target_clan_id",
					Label:       "Target Clan ID",
					Type:        "string",
					Placeholder: "0 = tất cả clan",
					Section:     "Phạm vi lọc",
				},
				{
					Key:         "mezon_channel_allowlist",
					Label:       "Channel Allowlist (CSV)",
					Type:        "csv",
					Placeholder: "channel_id_1,channel_id_2",
					Section:     "Phạm vi lọc",
					Description: "Để trống để theo dõi tất cả channel trong Clan.",
				},
			},
			Commands: []CommandSpec{
				{
					ID:          "reconnect",
					Label:       "Kết nối lại Mezon",
					Description: "Ngắt và kết nối lại socket Mezon Bots",
					Variant:     "secondary",
					QuickAction: true,
				},
			},
		},
		{
			ID:       "mezon_bot",
			Name:     "Mezon Bot (SDK)",
			Tier:     "core",
			Category: "mezon_core",
			Icon:     "bot",
			Subtitle: "Gửi DM thông báo kèm nút duyệt & nhận tương tác bấm nút",
			Triggers: []TriggerSpec{
				{
					Name:        "mezon_bot.onButtonClick",
					Description: "Phát khi owner bấm nút tương tác trên thẻ DM phê duyệt.",
					Params:      "Payload: { job_id, action, user_id }",
				},
			},
			Executes: []ActionSpec{
				{
					Name:        "mezon_bot.sendDMWithButtons",
					Description: "Gửi DM cho owner kèm thẻ tóm tắt và các nút tương tác HITL.",
					Params:      "Context: { title, summary, actions } -> Sends interactive DM",
				},
				{
					Name:        "mezon_bot.sendMessage",
					Description: "Gửi tin nhắn văn bản hoặc Embed vào Channel/DM.",
					Params:      "Input: { channel_id, content }",
				},
				{
					Name:        "mezon_bot.sendReaction",
					Description: "Thả emoji reaction vào tin nhắn qua Bot SDK.",
					Params:      "Input: { channel_id, message_id, emoji }",
				},
			},
			ConfigSchema: []ConfigField{
				{
					Key:         "mezon_bot_id",
					Label:       "Assistant Bot ID",
					Type:        "string",
					Placeholder: "1000000000000000002",
					Section:     "Bot Credentials",
				},
				{
					Key:         "mezon_bot_token",
					Label:       "Assistant Bot Token",
					Type:        "password",
					Secret:      true,
					Placeholder: "Nhập token mới để cập nhật",
					Section:     "Bot Credentials",
				},
				{
					Key:         "mezon_owner_id",
					Label:       "DM Target Owner ID",
					Type:        "string",
					Placeholder: "1000000000000000000",
					Section:     "Bot Credentials",
				},
			},
			Commands: []CommandSpec{
				{
					ID:          "reconnect",
					Label:       "Kết nối lại Mezon",
					Description: "Kết nối lại Assistant Bot SDK",
					Variant:     "secondary",
				},
			},
		},
		{
			ID:       "mezon_cli",
			Name:     "Mezon CLI MCP",
			Tier:     "core",
			Category: "mezon_core",
			Icon:     "terminal",
			Subtitle: "Thực thi phản hồi dưới quyền tài khoản Mezon Desktop (:3179)",
			Triggers: []TriggerSpec{},
			Executes: []ActionSpec{
				{
					Name:        "mezon_cli.replyToMessage",
					Description: "Đọc ngữ cảnh phiên và reply lại đúng tin nhắn gốc của người request.",
					Params:      `mezon mcp call reply_to_message --args '{"clan_id","channel_id","message_id","content"}'`,
				},
				{
					Name:        "mezon_cli.sendMessage",
					Description: "Gửi tin nhắn mới bằng tài khoản thật qua Mezon Desktop.",
					Params:      `mezon mcp call send_message --args '{"clan_id","channel_id","content"}'`,
				},
				{
					Name:        "mezon_cli.reactToMessage",
					Description: "Thả reaction vào tin nhắn bằng tài khoản thật.",
					Params:      `mezon mcp call react_to_message --args '{"clan_id","channel_id","message_id","emoji"}'`,
				},
				{
					Name:        "mezon_cli.fetchClans",
					Description: "Lấy danh sách Clans hiện có.",
					Params:      "mezon mcp call list_clans",
				},
			},
			ConfigSchema: []ConfigField{
				{
					Key:         "mezon_cli_bin",
					Label:       "Mezon CLI Binary",
					Type:        "string",
					Default:     "mezon",
					Placeholder: "mezon",
					Section:     "MCP Bridge",
				},
				{
					Key:         "mezon_send_cmd",
					Label:       "Custom Send Command (Optional)",
					Type:        "string",
					Placeholder: `mezon send -c %s -m %s`,
					Section:     "MCP Bridge",
					Description: "Tuỳ chọn fallback shell template với 2 tham số %s (channelID, content).",
				},
			},
			Commands: []CommandSpec{
				{
					ID:          "mcp-start",
					Label:       "Start MCP Bridge",
					Description: "Khởi động Mezon Desktop MCP server",
					Variant:     "primary",
				},
				{
					ID:          "mcp-stop",
					Label:       "Stop MCP Bridge",
					Description: "Dừng Mezon Desktop MCP server",
					Variant:     "danger",
				},
				{
					ID:          "refresh",
					Label:       "Refresh Session",
					Description: "Làm mới cache session của mezon CLI",
					Variant:     "secondary",
				},
			},
		},
		{
			ID:       "agent_runner",
			Name:     "Agent Runner",
			Tier:     "core",
			Category: "hybrid",
			Icon:     "cpu",
			Subtitle: "Chạy Coding Agent CLI (claude / codex / pi / …) & stream OTLP trace về Blazo",
			Triggers: []TriggerSpec{
				{
					Name:        "agent_runner.onProcessCompleted",
					Description: "Tự động phát ngay khi tiến trình agent hoàn tất và trả kết quả.",
					Params:      "Writes: { output, check_logs, exit_code }",
				},
			},
			Executes: []ActionSpec{
				{
					Name:        "agent_runner.runProcess",
					Description: "Spawn Coding Agent CLI trong worktree/repo tương ứng và thu thập stream output.",
					Params:      "Reads: { prompt, workdir } -> Emits onProcessCompleted",
				},
			},
			ConfigSchema: []ConfigField{
				{
					Key:         "agent_bin",
					Label:       "Coding Agent CLI Binary",
					Type:        "string",
					Default:     "claude",
					Placeholder: "claude / codex / pi / agy",
					Section:     "Agent Runtime",
				},
				{
					Key:         "agent_timeout",
					Label:       "Agent Execution Timeout",
					Type:        "duration",
					Default:     "15m0s",
					Placeholder: "15m",
					Section:     "Agent Runtime",
				},
				{
					Key:     "agent_stream_json",
					Label:   "Bật stream-json telemetry codec",
					Type:    "bool",
					Default: true,
					Section: "Agent Runtime",
				},
				{
					Key:         "worktree_base_dir",
					Label:       "Git Worktree Base Directory",
					Type:        "string",
					Default:     "/tmp/assistant-worktrees",
					Placeholder: "/tmp/assistant-worktrees",
					Section:     "Agent Runtime",
				},
				{
					Key:         "idempotency_ttl",
					Label:       "Job Idempotency TTL",
					Type:        "duration",
					Default:     "10m0s",
					Placeholder: "10m",
					Section:     "Agent Runtime",
				},
				{
					Key:     "blazo_enabled",
					Label:   "Bật Blazo OTLP Telemetry",
					Type:    "bool",
					Default: true,
					Section: "Observability (Blazo)",
				},
				{
					Key:         "blazo_endpoint",
					Label:       "Blazo OTLP Endpoint",
					Type:        "string",
					Default:     "http://127.0.0.1:4318",
					Placeholder: "http://127.0.0.1:4318",
					Section:     "Observability (Blazo)",
				},
			},
		},
		{
			ID:       "webhook",
			Name:     "HTTP Webhook",
			Tier:     "core",
			Category: "trigger",
			Icon:     "globe",
			Subtitle: "Cổng HTTP POST /api/v1/webhook tiếp nhận sự kiện bên ngoài",
			Triggers: []TriggerSpec{
				{
					Name:        "webhook.onReceived",
					Description: "Phát sự kiện vào Message Queue khi nhận được HTTP POST tại /api/v1/webhook.",
					Params:      "POST /api/v1/webhook",
				},
			},
			Executes: []ActionSpec{},
		},
	}
}

// BuiltinManifests is kept as an alias for CoreManifests for compatibility with v1 callers.
func BuiltinManifests() []PluginManifest {
	return CoreManifests()
}
