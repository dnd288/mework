package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultJevInstructionsSummary = `Classify incoming emails accurately for the mailbox owner according to custom policy instructions when provided.
- URGENT_CLIENT_WORK: Real client project emails, direct stakeholder deliverables, and urgent meeting requests.
- BUSINESS_LEAD: Genuine 1-on-1 sales/outsourcing inquiry or partnership proposal with concrete context. Reject generic template contact-form spam or reverse cold sales.
- EVENT_NOTICE: Event invitations, conference notices, or business-matching announcements (FYI only, no reply needed).
- HR_INTERNAL: Internal company messages relevant to management/operations (excluding routine automated admin notices).
- IRRELEVANT_ADMIN: Automated administrative/tax/overtime notices or technical form test emails.
- DEV_NOTIFICATION: Automated dev/cloud alerts (Teams, Azure DevOps, GitHub, GitLab, Jira, Entra PIM).
- ACCOUNT_SECURITY: Legitimate OTP/login/billing/security alerts from trusted providers.
- COLD_OUTREACH_MARKETING: Unsolicited B2B sales, backlinks, webinars, product offers, reverse pitches on contact form.
- SPAM_BOT: Contact-form gibberish/casino/canned template bots or junk blasts.
- PHISHING_SCAM: Spoofed IT/HR/cPanel/Webmail alerts, mismatched Return-Path, fake invoices/credentials theft.`

var jevCategoryCriteria = map[string]map[string]string{
	"URGENT_CLIENT_WORK": {
		"what":    "Active client project work, meeting invites, or direct stakeholder deliverables",
		"not_for": "Automated Teams/DevOps notifications or cold sales",
	},
	"BUSINESS_LEAD": {
		"what":    "Genuine 1-on-1 prospective customer inquiry with specific project details or real business partnership",
		"not_for": "Generic canned contact-form spam, reverse B2B pitches, bulk event invites, or automated admin notices",
	},
	"EVENT_NOTICE": {
		"what":    "Event invitations, summit reminders, or community announcements (FYI only)",
		"not_for": "Direct 1-on-1 client leads or unsolicited cold marketing",
	},
	"HR_INTERNAL": {
		"what":    "Internal company emails relevant to operations or management",
		"not_for": "Routine automated admin blasts or spoofed IT phishing",
	},
	"IRRELEVANT_ADMIN": {
		"what":    "Routine administrative/tax/OT confirmations sent to shared aliases, or test form submissions",
		"not_for": "Real client work or genuine sales leads",
	},
	"DEV_NOTIFICATION": {
		"what":    "Automated software/cloud system notifications (Teams, Azure DevOps, GitHub, GitLab, Jira, PIM, API tokens)",
		"not_for": "Direct human client messages",
	},
	"ACCOUNT_SECURITY": {
		"what":    "Legitimate OTP codes, login links, subscription receipts, or security alerts from trusted services",
		"not_for": "Phishing emails pretending to warn about quota/password/termination",
	},
	"COLD_OUTREACH_MARKETING": {
		"what":    "Unsolicited B2B sales outreach, SEO/backlink offers, promotional webinars/newsletters, reverse pitches via contact form",
		"not_for": "Genuine inbound software project inquiries",
	},
	"SPAM_BOT": {
		"what":    "Automated contact-form spam (gibberish, casino/Russian, or generic template bot blasts) and junk loan blasts",
		"not_for": "Real human project inquiries",
	},
	"PHISHING_SCAM": {
		"what":    "Phishing, spoofed internal IT/HR/cPanel/Webmail alerts with foreign Return-Path, or fake unpaid invoices",
		"not_for": "Genuine vendor security alerts",
	},
}

// SystemOneResponse represents TypeSafe AI System One /v1/systemone response payload.
type SystemOneResponse struct {
	Model   string                     `json:"model"`
	Answers map[string]SystemOneAnswer `json:"answers"`
}

type SystemOneAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice,omitempty"`
	Confidence    *float64           `json:"confidence,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Noul          *float64           `json:"noul,omitempty"`
}

// JevClient classifies emails individually via TypeSafe AI System One.
type JevClient struct {
	cfg              JevConfig
	instructionsText string
	httpClient       *http.Client
}

func NewJevClient(cfg JevConfig, instructionsFile string) *JevClient {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = "https://api.typesafe.ai"
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = "jev-latest"
	}
	if cfg.Timeout < 15*time.Second {
		cfg.Timeout = 45 * time.Second
	}
	return &JevClient{
		cfg:              cfg,
		instructionsText: loadInstructionsSummary(instructionsFile),
		httpClient: &http.Client{
			Timeout: cfg.Timeout,
		},
	}
}

func loadInstructionsSummary(instructionsFile string) string {
	instructionsFile = strings.TrimSpace(instructionsFile)
	if instructionsFile == "" {
		return defaultJevInstructionsSummary
	}
	raw, err := os.ReadFile(instructionsFile)
	if err != nil {
		return defaultJevInstructionsSummary
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return defaultJevInstructionsSummary
	}
	return truncateRunes(trimmed, 3500)
}

func (c *JevClient) ClassifyOne(ctx context.Context, msg EmailMessage) (ClassifiedEmail, error) {
	if strings.TrimSpace(c.cfg.BaseURL) == "" {
		return ClassifiedEmail{}, fmt.Errorf("missing TYPESAFE_BASE_URL for Jev client")
	}
	if strings.TrimSpace(c.cfg.APIKey) == "" {
		return ClassifiedEmail{}, fmt.Errorf("missing TYPESAFE_API_KEY for Jev client")
	}

	endpoint := strings.TrimRight(c.cfg.BaseURL, "/") + "/v1/systemone"
	payload := c.buildPayload(msg)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return ClassifiedEmail{}, err
	}

	parsed, err := c.sendWithRetry(ctx, endpoint, buf.Bytes())
	if err != nil {
		return ClassifiedEmail{}, err
	}
	return MapJevResponse(msg, parsed), nil
}

func (c *JevClient) buildPayload(msg EmailMessage) map[string]any {
	var bodyExcerpt any
	if msg.ContactForm == nil && strings.TrimSpace(msg.BodyText) != "" {
		bodyExcerpt = truncateRunes(msg.BodyText, 800)
	}
	toList := msg.ToEmails
	if len(toList) > 5 {
		toList = toList[:5]
	}

	state := map[string]any{
		"recipient_role":      "Mailbox owner (follow custom policy_instructions if supplied)",
		"policy_instructions": c.instructionsText,
		"email": map[string]any{
			"id":           msg.ID,
			"from_name":    msg.FromName,
			"from_email":   msg.FromEmail,
			"return_path":  msg.ReturnPath,
			"auth_results": msg.AuthResults,
			"to":           toList,
			"subject":      msg.Subject,
			"date":         msg.DateISO,
			"contact_form": msg.ContactForm,
			"body_excerpt": bodyExcerpt,
		},
	}

	questions := map[string]any{
		"category": map[string]any{
			"type": "choice",
			"instructions": map[string]any{
				"question": "Which email category best fits this email under `policy_instructions` for the recipient?",
				"inspect":  []string{"`email.from_email`", "`email.return_path`", "`email.to`", "`email.subject`", "`email.contact_form`", "`email.body_excerpt`"},
			},
			"criteria": jevCategoryCriteria,
		},
		"is_spam_or_junk": map[string]any{
			"type":         "noul",
			"instructions": "Is this email automated spam, a canned template bot submission, or unsolicited cold outreach/marketing?",
			"criteria": map[string]string{
				"true":  "Bot spam, generic template contact form submission, or unsolicited cold sales/marketing",
				"false": "Genuine client work, concrete 1-on-1 business inquiry, internal company mail, event notice, dev/security alert",
			},
		},
		"is_phishing_or_spoof": map[string]any{
			"type":         "noul",
			"instructions": "Is this email phishing, credential harvesting, fake invoice, or spoofing the owner's organization domain?",
			"criteria": map[string]string{
				"true":  "Spoofed internal/IT/cPanel/Webmail alert, mismatched return_path, or fake overdue invoice",
				"false": "Authentic email from a legitimate sender",
			},
		},
		"is_irrelevant_tax_or_ot": map[string]any{
			"type":         "noul",
			"instructions": "Is this an automated administrative/tax notice or routine confirmation sent to a shared alias that needs no owner action?",
			"criteria": map[string]string{
				"true":  "Routine admin/tax notice, automated confirmation to shared alias, or technical test email",
				"false": "Relevant business lead, client project, event notice, or other category",
			},
		},
		"needs_reply": map[string]any{
			"type":         "noul",
			"instructions": "Does the mailbox owner need to write a reply to this email?",
			"criteria": map[string]string{
				"true":  "A real client or genuine business lead expecting a response",
				"false": "FYI notifications (events, Teams, security alerts), spam, cold sales, or routine admin",
			},
		},
	}

	return map[string]any{
		"model":     c.cfg.Model,
		"state":     state,
		"questions": questions,
	}
}

func (c *JevClient) sendWithRetry(ctx context.Context, endpoint string, reqBody []byte) (SystemOneResponse, error) {
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
		if err != nil {
			return SystemOneResponse{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if attempt < maxAttempts && ctx.Err() == nil {
				if sleepErr := sleepContext(ctx, time.Duration(1<<attempt)*time.Second); sleepErr != nil {
					return SystemOneResponse{}, sleepErr
				}
				continue
			}
			return SystemOneResponse{}, err
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			return SystemOneResponse{}, readErr
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var parsed SystemOneResponse
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return SystemOneResponse{}, fmt.Errorf("parse Jev System One response: %w", err)
			}
			if len(parsed.Answers) == 0 {
				return SystemOneResponse{}, fmt.Errorf("Jev System One returned empty answers: %s", string(raw))
			}
			return parsed, nil
		}

		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < maxAttempts {
			if sleepErr := sleepContext(ctx, time.Duration(1<<attempt)*time.Second); sleepErr != nil {
				return SystemOneResponse{}, sleepErr
			}
			continue
		}

		return SystemOneResponse{}, fmt.Errorf("Jev System One HTTP %d (%s): %s", resp.StatusCode, endpoint, strings.TrimSpace(string(raw)))
	}
	return SystemOneResponse{}, fmt.Errorf("Jev System One retry budget exhausted")
}

// MapJevResponse translates Choice + Noul probabilities into ClassifiedEmail using System One guardrails.
func MapJevResponse(msg EmailMessage, resp SystemOneResponse) ClassifiedEmail {
	catCode := "COLD_OUTREACH_MARKETING"
	confidence := 0.85

	if catAns, ok := lookupAnswer(resp.Answers, "category"); ok && strings.TrimSpace(catAns.Choice) != "" {
		candidate := strings.ToUpper(strings.TrimSpace(catAns.Choice))
		if _, known := CategoryByCode[candidate]; known {
			catCode = candidate
			if p, hasProb := lookupProb(catAns.Probabilities, catAns.Choice); hasProb {
				confidence = p
			} else if catAns.Confidence != nil {
				confidence = *catAns.Confidence
			}
		}
	}

	pSpam := getNoulProb(resp.Answers, "is_spam_or_junk")
	pPhish := getNoulProb(resp.Answers, "is_phishing_or_spoof")
	pIrrel := getNoulProb(resp.Answers, "is_irrelevant_tax_or_ot")
	pReply := getNoulProb(resp.Answers, "needs_reply")

	if pPhish >= 0.85 {
		catCode = "PHISHING_SCAM"
		if pPhish > confidence {
			confidence = pPhish
		}
	} else if pIrrel >= 0.80 {
		catCode = "IRRELEVANT_ADMIN"
		if pIrrel > confidence {
			confidence = pIrrel
		}
	} else if (catCode == "BUSINESS_LEAD" || catCode == "URGENT_CLIENT_WORK") && pSpam >= 0.75 {
		if msg.ContactForm != nil {
			catCode = "SPAM_BOT"
		} else {
			catCode = "COLD_OUTREACH_MARKETING"
		}
		confidence = pSpam
	}

	if confidence < 0 {
		confidence = 0
	} else if confidence > 1 {
		confidence = 1
	}

	meta := CategoryByCode[catCode]
	needsReply := catCode != "EVENT_NOTICE" && ProtectedCategories[catCode] && pReply >= 0.55
	reason := fmt.Sprintf("Jev (%s): %s [p=%.2f, spam=%.2f, phish=%.2f]", resp.Model, catCode, confidence, pSpam, pPhish)

	return ClassifiedEmail{
		ID:           msg.ID,
		MessageID:    msg.MessageID,
		Category:     meta.Code,
		Priority:     meta.Priority,
		Confidence:   confidence,
		Action:       meta.DefaultAction,
		TargetFolder: meta.TargetFolder,
		ImapLabel:    meta.ImapLabel,
		NeedsReply:   boolPtr(needsReply),
		Reason:       reason,
		Source:       "jev",
		Subject:      msg.Subject,
		FromDisplay:  msg.FormatFromDisplay(),
		DateISO:      msg.DateISO,
	}
}

func lookupAnswer(answers map[string]SystemOneAnswer, key string) (SystemOneAnswer, bool) {
	if a, ok := answers[key]; ok {
		return a, true
	}
	for k, v := range answers {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return SystemOneAnswer{}, false
}

func lookupProb(probs map[string]float64, choice string) (float64, bool) {
	if probs == nil {
		return 0, false
	}
	if v, ok := probs[choice]; ok {
		return v, true
	}
	for k, v := range probs {
		if strings.EqualFold(k, choice) {
			return v, true
		}
	}
	return 0, false
}

func getNoulProb(answers map[string]SystemOneAnswer, key string) float64 {
	if ans, ok := lookupAnswer(answers, key); ok && ans.Noul != nil {
		return *ans.Noul
	}
	return 0
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
