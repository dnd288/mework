package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const openAIBaseSystemPrompt = `Bạn là hệ thống phân loại email thông minh cho trợ lý cá nhân (hãy ưu tiên tuân theo policy riêng của người dùng nếu được đính kèm bên dưới).

Hãy phân loại từng email trong danh sách JSON của người dùng vào ĐÚNG MỘT trong các ` + "`category`" + ` sau:
1. ` + "`URGENT_CLIENT_WORK`" + `: Email dự án/khách hàng thực tế, trao đổi trực tiếp cần chú ý, lịch họp hoặc deliverable khẩn.
2. ` + "`BUSINESS_LEAD`" + `: Khách hàng thực sự liên hệ qua form website (hỏi dịch vụ phần mềm, hợp tác kinh doanh có ngữ cảnh cụ thể) HOẶC đối tác thật gửi đề xuất hợp tác 1-1. Lưu ý: PHẢI phân biệt kỹ khách thật với bot spam dùng câu mẫu chung (` + "`I would like more information. Please contact me by email...`" + `) hoặc chào hàng ngược trên form!
3. ` + "`EVENT_NOTICE`" + `: Thư mời hội nghị, diễn đàn, kết nối doanh nghiệp, newsletter sự kiện. Chỉ thông báo (FYI), không cần trả lời.
4. ` + "`HR_INTERNAL`" + `: Email nội bộ công ty liên quan tới điều hành / nhân sự chung. Các thư xác nhận/hành chính lặp lại gửi vào alias chung (` + "`sales@`" + `, ` + "`info@`" + `) không cần xử lý -> xếp vào ` + "`IRRELEVANT_ADMIN`" + `.
5. ` + "`IRRELEVANT_ADMIN`" + `: Thông báo hành chính / thuế tự động, xác nhận lặp lại gửi vào alias chung, hoặc email test kỹ thuật (` + "`test@example.com`" + `, ` + "`hello baseline`" + `).
6. ` + "`DEV_NOTIFICATION`" + `: Thông báo kỹ thuật tự động từ hệ thống phần mềm/cloud (Teams, Azure DevOps, GitHub, GitLab, Jira, cloud IAM/billing).
7. ` + "`ACCOUNT_SECURITY`" + `: Mã đăng nhập OTP, hóa đơn/gia hạn thuê bao, cảnh báo bảo mật thật từ dịch vụ uy tín.
8. ` + "`COLD_OUTREACH_MARKETING`" + `: Email chào hàng B2B không yêu cầu (cold sales, SEO backlink, chào bán sản phẩm, mời webinar/tạp chí, chào hàng ngược qua form website).
9. ` + "`SPAM_BOT`" + `: Bot spam điền form website (chuỗi ngẫu nhiên, casino/tiếng Nga, hoặc mẫu spam tiếng Anh tự động ` + `"I would like more information. Please contact me by email..."` + `) hoặc rác quảng cáo tự động.
10. ` + "`PHISHING_SCAM`" + `: Email lừa đảo / giả mạo IT Support / Webmail / cPanel / Mail Delivery / HR / hóa đơn giả mạo từ tên miền lạ hoặc giả danh nội bộ với ` + "`return_path`" + ` lạ.

Quy tắc gán ` + "`action`" + ` và ` + "`target_folder`" + `:
- ` + "`URGENT_CLIENT_WORK`" + ` hoặc ` + "`BUSINESS_LEAD`" + ` -> ` + "`action`" + `: ` + `"star_keep"` + `, ` + "`target_folder`" + `: ` + `"INBOX"` + `, ` + "`priority`" + `: ` + `"HIGH"` + `
- ` + "`EVENT_NOTICE`" + ` -> ` + "`action`" + `: ` + `"keep_inbox"` + `, ` + "`target_folder`" + `: ` + `"INBOX"` + `, ` + "`priority`" + `: ` + `"MEDIUM"` + `
- ` + "`HR_INTERNAL`" + ` -> ` + "`action`" + `: ` + `"keep_inbox"` + `, ` + "`target_folder`" + `: ` + `"INBOX"` + `, ` + "`priority`" + `: ` + `"HIGH"` + `
- ` + "`DEV_NOTIFICATION`" + ` hoặc ` + "`ACCOUNT_SECURITY`" + ` -> ` + "`action`" + `: ` + `"keep_inbox"` + `, ` + "`target_folder`" + `: ` + `"INBOX"` + `, ` + "`priority`" + `: ` + `"MEDIUM"` + `
- ` + "`IRRELEVANT_ADMIN`" + ` hoặc ` + "`COLD_OUTREACH_MARKETING`" + ` -> ` + "`action`" + `: ` + `"archive"` + `, ` + "`target_folder`" + `: ` + `"Archive"` + `, ` + "`priority`" + `: ` + `"LOW"` + `
- ` + "`SPAM_BOT`" + ` -> ` + "`action`" + `: ` + `"move_spam"` + `, ` + "`target_folder`" + `: ` + `"Spam"` + `, ` + "`priority`" + `: ` + `"JUNK"` + `
- ` + "`PHISHING_SCAM`" + ` -> ` + "`action`" + `: ` + `"move_trash"` + `, ` + "`target_folder`" + `: ` + `"Trash"` + `, ` + "`priority`" + `: ` + `"JUNK"` + `

CHỈ trả về một JSON object hợp lệ có trường ` + `"results"` + ` là mảng kết quả (không kèm markdown giải thích):
{"results": [{"id": "...", "category": "...", "priority": "HIGH|MEDIUM|LOW|JUNK", "confidence": 0.95, "action": "...", "target_folder": "...", "reason": "Giải thích ngắn gọn bằng tiếng Việt (dưới 18 từ)"}]}`

// LLMClassificationItem maps one object in the OpenAI-compatible JSON result list.
type LLMClassificationItem struct {
	ID           string   `json:"id"`
	Category     string   `json:"category"`
	Priority     string   `json:"priority"`
	Confidence   *float64 `json:"confidence"`
	Action       string   `json:"action"`
	TargetFolder string   `json:"target_folder"`
	Reason       string   `json:"reason"`
}

// OpenAIClient classifies batches of emails using any OpenAI-compatible chat/completions endpoint.
type OpenAIClient struct {
	cfg          OpenAIConfig
	systemPrompt string
	httpClient   *http.Client
}

func NewOpenAIClient(cfg OpenAIConfig, instructionsFile string) *OpenAIClient {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = "gpt-4o-mini"
	}
	if cfg.Timeout < 15*time.Second {
		cfg.Timeout = 120 * time.Second
	}
	return &OpenAIClient{
		cfg:          cfg,
		systemPrompt: buildOpenAISystemPrompt(instructionsFile),
		httpClient: &http.Client{
			Timeout: cfg.Timeout,
		},
	}
}

func buildOpenAISystemPrompt(instructionsFile string) string {
	instructionsFile = strings.TrimSpace(instructionsFile)
	if instructionsFile == "" {
		return openAIBaseSystemPrompt
	}
	raw, err := os.ReadFile(instructionsFile)
	if err != nil {
		return openAIBaseSystemPrompt
	}
	extra := strings.TrimSpace(string(raw))
	if extra == "" {
		return openAIBaseSystemPrompt
	}
	extra = truncateRunes(extra, 3500)
	return fmt.Sprintf("%s\n\n--- INSTRUCTION FILE (%s) ---\n%s", openAIBaseSystemPrompt, filepath.Base(instructionsFile), extra)
}

func (c *OpenAIClient) ClassifyBatch(ctx context.Context, batch []EmailMessage) ([]ClassifiedEmail, error) {
	if strings.TrimSpace(c.cfg.BaseURL) == "" {
		return nil, fmt.Errorf("missing EMAIL_LLM_BASE_URL (or OPENAI_BASE_URL)")
	}
	lowerBase := strings.ToLower(c.cfg.BaseURL)
	isLocal := strings.Contains(lowerBase, "localhost") || strings.Contains(lowerBase, "127.0.0.1")
	if !isLocal && strings.TrimSpace(c.cfg.APIKey) == "" {
		return nil, fmt.Errorf("missing API key for OpenAI-compatible classifier endpoint (%s)", c.cfg.BaseURL)
	}

	userPrompt, err := buildBatchJSONPayload(batch)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"

	rawContent, err := c.sendWithRetry(ctx, endpoint, userPrompt, true)
	if err != nil {
		return nil, err
	}
	items, err := ParseLLMItems(rawContent)
	if err != nil {
		return nil, err
	}

	byID := make(map[string]LLMClassificationItem, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.ID) != "" {
			byID[strings.ToLower(strings.TrimSpace(item.ID))] = item
		}
	}

	results := make([]ClassifiedEmail, 0, len(batch))
	for _, msg := range batch {
		item := byID[strings.ToLower(strings.TrimSpace(msg.ID))]
		catCode := strings.ToUpper(strings.TrimSpace(item.Category))
		meta, ok := CategoryByCode[catCode]
		if !ok {
			catCode = "COLD_OUTREACH_MARKETING"
			meta = CategoryByCode[catCode]
		}
		needsReply := catCode == "URGENT_CLIENT_WORK" || catCode == "BUSINESS_LEAD" || catCode == "HR_INTERNAL"
		conf := 0.85
		if item.Confidence != nil && *item.Confidence >= 0 && *item.Confidence <= 1 {
			conf = *item.Confidence
		}
		results = append(results, ClassifiedEmail{
			ID:           msg.ID,
			MessageID:    msg.MessageID,
			Category:     catCode,
			Priority:     firstNonEmpty(item.Priority, meta.Priority),
			Confidence:   conf,
			Action:       firstNonEmpty(item.Action, meta.DefaultAction),
			TargetFolder: firstNonEmpty(item.TargetFolder, meta.TargetFolder),
			ImapLabel:    meta.ImapLabel,
			NeedsReply:   boolPtr(needsReply),
			Reason:       firstNonEmpty(item.Reason, meta.Label),
			Source:       "llm",
			Subject:      msg.Subject,
			FromDisplay:  msg.FormatFromDisplay(),
			DateISO:      msg.DateISO,
		})
	}
	return results, nil
}

func buildBatchJSONPayload(batch []EmailMessage) (string, error) {
	items := make([]map[string]any, 0, len(batch))
	for _, m := range batch {
		from := m.FromEmail
		if strings.TrimSpace(m.FromName) != "" {
			from = fmt.Sprintf("%s <%s>", m.FromName, m.FromEmail)
		}
		to := m.ToEmails
		if len(to) > 3 {
			to = to[:3]
		}
		var bodyExcerpt any
		if m.ContactForm == nil && strings.TrimSpace(m.BodyText) != "" {
			bodyExcerpt = truncateRunes(m.BodyText, 420)
		}
		items = append(items, map[string]any{
			"id":                  m.ID,
			"from":                from,
			"return_path":         m.ReturnPath,
			"auth_results":        m.AuthResults,
			"to":                  to,
			"subject":             m.Subject,
			"date":                m.DateISO,
			"contact_form_parsed": m.ContactForm,
			"body_excerpt":        bodyExcerpt,
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(items); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

func (c *OpenAIClient) sendWithRetry(ctx context.Context, endpoint, userPrompt string, useJSONFormat bool) (string, error) {
	const maxAttempts = 3
	tryJSONFormat := useJSONFormat

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		payload := map[string]any{
			"model": c.cfg.Model,
			"messages": []map[string]string{
				{"role": "system", "content": c.systemPrompt},
				{"role": "user", "content": userPrompt},
			},
			"temperature": c.cfg.Temperature,
		}
		if tryJSONFormat {
			payload["response_format"] = map[string]string{"type": "json_object"}
		}

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(payload); err != nil {
			return "", err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buf.Bytes()))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		if strings.TrimSpace(c.cfg.APIKey) != "" {
			req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if attempt < maxAttempts && ctx.Err() == nil {
				if sleepErr := sleepContext(ctx, time.Duration(1<<attempt)*time.Second); sleepErr != nil {
					return "", sleepErr
				}
				continue
			}
			return "", err
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			return "", readErr
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var parsed struct {
				Choices []struct {
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return "", fmt.Errorf("parse OpenAI response: %w", err)
			}
			if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
				return "", fmt.Errorf("OpenAI-compatible endpoint returned empty content: %s", string(raw))
			}
			return parsed.Choices[0].Message.Content, nil
		}

		if resp.StatusCode == http.StatusBadRequest && tryJSONFormat {
			tryJSONFormat = false
			attempt--
			continue
		}

		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < maxAttempts {
			if sleepErr := sleepContext(ctx, time.Duration(1<<attempt)*time.Second); sleepErr != nil {
				return "", sleepErr
			}
			continue
		}

		return "", fmt.Errorf("OpenAI-compatible HTTP %d (%s): %s", resp.StatusCode, endpoint, strings.TrimSpace(string(raw)))
	}
	return "", fmt.Errorf("OpenAI-compatible retry budget exhausted")
}

// ParseLLMItems extracts classification entries from raw LLM text or markdown-fenced JSON.
func ParseLLMItems(rawContent string) ([]LLMClassificationItem, error) {
	text := strings.TrimSpace(rawContent)
	if strings.HasPrefix(text, "```") {
		if idx := strings.IndexByte(text, '\n'); idx > 0 {
			text = text[idx+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
		text = strings.TrimSpace(text)
	}

	objStart := strings.IndexByte(text, '{')
	arrStart := strings.IndexByte(text, '[')

	if objStart >= 0 && (arrStart < 0 || objStart < arrStart) {
		if objEnd := strings.LastIndexByte(text, '}'); objEnd > objStart {
			var objMap map[string]json.RawMessage
			if err := json.Unmarshal([]byte(text[objStart:objEnd+1]), &objMap); err == nil {
				for _, prop := range []string{"results", "items", "classifications", "data"} {
					if rawArr, ok := objMap[prop]; ok {
						var items []LLMClassificationItem
						if err := json.Unmarshal(rawArr, &items); err == nil {
							return items, nil
						}
					}
				}
			}
		}
	}

	if arrStart >= 0 {
		if arrEnd := strings.LastIndexByte(text, ']'); arrEnd > arrStart {
			var items []LLMClassificationItem
			if err := json.Unmarshal([]byte(text[arrStart:arrEnd+1]), &items); err == nil {
				return items, nil
			}
		}
	}

	return nil, fmt.Errorf("unable to parse classification JSON from LLM response: %s", truncateRunes(rawContent, 300))
}
