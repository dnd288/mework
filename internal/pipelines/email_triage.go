package pipelines

import (
	"context"
	"fmt"
	"strings"
	"time"

	"mework/internal/agent"
	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/telemetry"
)

type EmailTriagePipeline struct {
	cfg           *config.Config
	telemetry     *telemetry.Client
	emailIngestor *email.Ingestor
	mailClient    email.MailboxClient
}

func NewEmailTriagePipeline(cfg *config.Config) *EmailTriagePipeline {
	return &EmailTriagePipeline{
		cfg:       cfg,
		telemetry: telemetry.NewClient(cfg.BlazoEndpoint, cfg.BlazoEnabled),
	}
}

func (p *EmailTriagePipeline) WithTelemetry(client *telemetry.Client) *EmailTriagePipeline {
	if client != nil {
		p.telemetry = client
	}
	return p
}

func (p *EmailTriagePipeline) WithEmailIngestor(ing *email.Ingestor) *EmailTriagePipeline {
	if ing != nil {
		p.emailIngestor = ing
	}
	return p
}

func (p *EmailTriagePipeline) WithMailClient(client email.MailboxClient) *EmailTriagePipeline {
	if client != nil {
		p.mailClient = client
	}
	return p
}

func (p *EmailTriagePipeline) readEmailBody(ctx context.Context, emailID string) (string, error) {
	if p.mailClient != nil {
		return email.ReadMessageBodyWithClient(ctx, p.mailClient, emailID)
	}
	if p.emailIngestor != nil {
		return p.emailIngestor.ReadBody(ctx, emailID)
	}
	return email.ReadMessageBodyWithClient(ctx, email.NewIMAPClient(p.cfg.GetEmailSettings().Account), emailID)
}

func (p *EmailTriagePipeline) Name() string {
	return "email_triage"
}

func (p *EmailTriagePipeline) Execute(ctx context.Context, payload map[string]any) (result string, execErr error) {
	jobID, _ := payload["job_id"].(string)
	if jobID == "" {
		jobID = fmt.Sprintf("email-%d", time.Now().UnixNano())
	}

	emailID, _ := payload["email_id"].(string)
	category, _ := payload["category"].(string)
	if category == "" {
		category = "IMPORTANT"
	}
	subject, _ := payload["subject"].(string)
	fromDisplay, _ := payload["from_display"].(string)
	replyTo, _ := payload["reply_to"].(string)
	reason, _ := payload["reason"].(string)
	priority, _ := payload["priority"].(string)
	if priority == "" {
		priority = "HIGH"
	}
	emailBody, _ := payload["email_body"].(string)

	generateDraft, _ := payload["generate_draft"].(bool)
	if !generateDraft {
		if reworkOf, ok := payload["rework_of"].(string); ok && strings.TrimSpace(reworkOf) != "" {
			generateDraft = true
		}
	}

	agentCfg := p.cfg.GetAgentSettings()
	blazoEndpoint, _ := p.cfg.GetBlazoSettings()

	agentName := fmt.Sprintf("email_triage:%s", strings.ToLower(category))
	runAttrs := map[string]any{
		"pipeline":       p.Name(),
		"email_id":       emailID,
		"category":       category,
		"priority":       priority,
		"subject":        subject,
		"from_display":   fromDisplay,
		"reply_to":       replyTo,
		"generate_draft": generateDraft,
		"agent_bin":      agentCfg.Binary,
	}

	tracker := p.telemetry.StartRun(ctx, jobID, agentName, runAttrs)
	defer func() {
		tracker.Finish(ctx, map[string]any{
			"output_length": len(result),
		}, execErr)
	}()

	// 1. Read full email body natively via IMAP if not already supplied in payload
	if strings.TrimSpace(emailBody) == "" && emailID != "" {
		readStart := time.Now()
		body, err := p.readEmailBody(ctx, emailID)
		readEnd := time.Now()
		if err != nil {
			tracker.RecordSpan(ctx, "tool.mail_read", telemetry.SpanTypeTool, readStart, readEnd, map[string]any{
				"tool.name": "mail_read",
				"email_id":  emailID,
			}, err)
			if generateDraft {
				// Fall back to classifier reason/subject if IMAP read fails during draft generation
				emailBody = fmt.Sprintf("(Không đọc được body chi tiết từ IMAP read; Lý do phân loại: %s)", reason)
			}
		} else {
			emailBody = body
			tracker.RecordSpan(ctx, "tool.mail_read", telemetry.SpanTypeTool, readStart, readEnd, map[string]any{
				"tool.name":   "mail_read",
				"email_id":    emailID,
				"body_length": len(emailBody),
			}, nil)
		}
	}

	// Fast path (default on initial ingest): only use API classification + body excerpt without spawning coding agent.
	if !generateDraft {
		var summaryLines []string
		if strings.TrimSpace(reason) != "" {
			summaryLines = append(summaryLines, fmt.Sprintf("• Phân loại API (%s / %s): %s", category, priority, strings.TrimSpace(reason)))
		} else {
			summaryLines = append(summaryLines, fmt.Sprintf("• Phân loại API: %s (%s)", category, priority))
		}
		snippet := strings.TrimSpace(emailBody)
		if snippet != "" {
			runes := []rune(snippet)
			if len(runes) > 600 {
				snippet = string(runes[:600]) + "…"
			}
			summaryLines = append(summaryLines, "📄 Trích lược nội dung:\n"+snippet)
		}
		if strings.EqualFold(category, "EVENT_NOTICE") {
			summaryLines = append(summaryLines, "📢 Thông báo sự kiện/hội nghị — chỉ thông báo (FYI), không cần phản hồi.")
		} else {
			summaryLines = append(summaryLines, "💡 Chưa tạo Draft Reply. Bấm nút [✍️ Tạo Draft Reply] nếu cần gọi Agent soạn thư trả lời.")
		}
		return fmt.Sprintf("===SUMMARY===\n%s\n===DRAFT_REPLY===\n", strings.Join(summaryLines, "\n\n")), nil
	}

	// 2. On-demand Draft Generation: Spawn AI Agent to summarize the email and draft a professional reply
	agentTimeout := agentCfg.Timeout
	if agentTimeout <= 0 {
		agentTimeout = 5 * time.Minute
	}

	headerInstruction := strings.TrimSpace(agentCfg.EmailTriagePrompt)
	if headerInstruction == "" {
		headerInstruction = config.DefaultEmailTriagePrompt
	}

	prompt := fmt.Sprintf(
		"%s\n\n"+
			"- Nhóm phân loại: %s (Ghi chú: %s)\n"+
			"- Người gửi: %s (Reply-To: %s)\n"+
			"- Tiêu đề (Subject): %s\n"+
			"- Nội dung email:\n%s\n\n"+
			"Yêu cầu định dạng đầu ra (BẮT BUỘC giữ nguyên 2 dòng tag):\n"+
			"===SUMMARY===\n"+
			"(Tóm tắt ngắn gọn 2-4 gạch đầu dòng bằng Tiếng Việt về nội dung chính, mức độ khẩn cấp và hành động cần làm)\n"+
			"===DRAFT_REPLY===\n"+
			"(Chỉ viết phần thân email trả lời hoàn chỉnh, lịch sự, chuyên nghiệp bằng cùng ngôn ngữ với người gửi, sẵn sàng gửi đi qua SMTP, không kèm giải thích thừa bên ngoài)",
		headerInstruction, category, reason, fromDisplay, replyTo, subject, emailBody,
	)

	tracker.Log(ctx, "info", fmt.Sprintf("Spawning coding agent for email_triage: %s", agentCfg.Binary), "", map[string]any{
		"email_id": emailID,
		"subject":  subject,
	})

	res, runErr := agent.Run(ctx, agent.Request{
		Binary:        agentCfg.Binary,
		Prompt:        prompt,
		Timeout:       agentTimeout,
		StreamJSON:    agentCfg.StreamJSON,
		BlazoEndpoint: blazoEndpoint,
	}, tracker)
	if runErr != nil {
		return res.Output, runErr
	}
	return res.Output, nil
}
