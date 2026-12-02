package email

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// CategoryMeta defines metadata and routing rules for each email classification bucket.
type CategoryMeta struct {
	Code          string
	Label         string
	Priority      string
	DefaultAction string
	TargetFolder  string
	ImapLabel     string
}

var AllCategories = []CategoryMeta{
	{Code: "URGENT_CLIENT_WORK", Label: "Công việc / Khách hàng (Dự án)", Priority: "HIGH", DefaultAction: "star_keep", TargetFolder: "INBOX", ImapLabel: "AI_Client"},
	{Code: "BUSINESS_LEAD", Label: "Lead khách hàng / Hợp tác thật", Priority: "HIGH", DefaultAction: "star_keep", TargetFolder: "INBOX", ImapLabel: "AI_Lead"},
	{Code: "EVENT_NOTICE", Label: "Sự kiện / Hội nghị (FYI)", Priority: "MEDIUM", DefaultAction: "keep_inbox", TargetFolder: "INBOX", ImapLabel: "AI_Event"},
	{Code: "HR_INTERNAL", Label: "Nội bộ công ty / Nhân sự", Priority: "HIGH", DefaultAction: "keep_inbox", TargetFolder: "INBOX", ImapLabel: "AI_Internal"},
	{Code: "IRRELEVANT_ADMIN", Label: "Hành chính / Thông báo không cần xử lý", Priority: "LOW", DefaultAction: "archive", TargetFolder: "Archive", ImapLabel: "AI_Irrelevant"},
	{Code: "DEV_NOTIFICATION", Label: "Thông báo Dev / Teams / DevOps", Priority: "MEDIUM", DefaultAction: "keep_inbox", TargetFolder: "INBOX", ImapLabel: "AI_Dev"},
	{Code: "ACCOUNT_SECURITY", Label: "Bảo mật / Tài khoản / Hóa đơn", Priority: "MEDIUM", DefaultAction: "keep_inbox", TargetFolder: "INBOX", ImapLabel: "AI_Security"},
	{Code: "COLD_OUTREACH_MARKETING", Label: "Quảng cáo / Cold Sales / Webinar", Priority: "LOW", DefaultAction: "archive", TargetFolder: "Archive", ImapLabel: "AI_Marketing"},
	{Code: "SPAM_BOT", Label: "Bot Spam (Contact Form / Casino / Rác)", Priority: "JUNK", DefaultAction: "move_spam", TargetFolder: "Spam", ImapLabel: "AI_Spam"},
	{Code: "PHISHING_SCAM", Label: "Giả mạo / Lừa đảo (Phishing)", Priority: "JUNK", DefaultAction: "move_trash", TargetFolder: "Trash", ImapLabel: "AI_Phishing"},
}

var (
	CategoryByCode      map[string]CategoryMeta
	ProtectedCategories = map[string]bool{
		"URGENT_CLIENT_WORK": true,
		"BUSINESS_LEAD":      true,
		"EVENT_NOTICE":       true,
		"HR_INTERNAL":        true,
	}
	AllImapLabels []string
)

func init() {
	CategoryByCode = make(map[string]CategoryMeta, len(AllCategories))
	AllImapLabels = make([]string, 0, len(AllCategories))
	for _, c := range AllCategories {
		CategoryByCode[strings.ToUpper(c.Code)] = c
		if c.ImapLabel != "" {
			AllImapLabels = append(AllImapLabels, c.ImapLabel)
		}
	}
}

// ContactFormFields stores structured fields parsed from website contact form emails.
type ContactFormFields struct {
	SenderName string `json:"sender_name,omitempty"`
	Email      string `json:"email,omitempty"`
	Phone      string `json:"phone,omitempty"`
	Message    string `json:"message,omitempty"`
}

// EmailMessage represents a fetched IMAP message normalized for classification.
type EmailMessage struct {
	ID             string             `json:"id"`
	MessageID      string             `json:"message_id"`
	Subject        string             `json:"subject"`
	FromName       string             `json:"from_name"`
	FromEmail      string             `json:"from_email"`
	ToEmails       []string           `json:"to_emails"`
	ReturnPath     string             `json:"return_path"`
	AuthResults    string             `json:"auth_results"`
	DateISO        string             `json:"date_iso"`
	InternalDateMs int64              `json:"internal_date_ms"`
	Unread         bool               `json:"unread"`
	Starred        bool               `json:"starred"`
	LabelIDs       []string           `json:"label_ids"`
	Snippet        string             `json:"snippet"`
	BodyText       string             `json:"body_text"`
	ContactForm    *ContactFormFields `json:"contact_form,omitempty"`
}

// FormatFromDisplay builds a human-readable sender string, preferring parsed contact form fields when present.
func (m EmailMessage) FormatFromDisplay() string {
	if m.ContactForm != nil && (strings.TrimSpace(m.ContactForm.SenderName) != "" || strings.TrimSpace(m.ContactForm.Email) != "") {
		name := strings.TrimSpace(m.ContactForm.SenderName)
		if name == "" {
			name = "Unknown"
		}
		return fmt.Sprintf("Form: %s <%s>", name, m.ContactForm.Email)
	}
	if strings.TrimSpace(m.FromName) == "" {
		return fmt.Sprintf("<%s>", m.FromEmail)
	}
	return fmt.Sprintf("%s <%s>", m.FromName, m.FromEmail)
}

// ClassifiedEmail holds the classification decision for one message and mirrors classifier-cache.json.
type ClassifiedEmail struct {
	ID           string  `json:"id"`
	MessageID    string  `json:"message_id"`
	Category     string  `json:"category"`
	Priority     string  `json:"priority"`
	Confidence   float64 `json:"confidence"`
	Action       string  `json:"action"`
	TargetFolder string  `json:"target_folder"`
	ImapLabel    string  `json:"imap_label,omitempty"`
	NeedsReply   *bool   `json:"needs_reply,omitempty"`
	Reason       string  `json:"reason"`
	Source       string  `json:"source"`
	Subject      string  `json:"subject"`
	FromDisplay  string  `json:"from_display"`
	DateISO      string  `json:"date_iso"`
}

type ClassificationStats struct {
	Total      int `json:"total"`
	FromCache  int `json:"from_cache"`
	FromRules  int `json:"from_rules"`
	FromJev    int `json:"from_jev"`
	FromLLM    int `json:"from_llm"`
	LLMBatches int `json:"llm_batches"`
}

type ExecutionSummary struct {
	CreatedFolders       []string       `json:"created_folders"`
	Labeled              map[string]int `json:"labeled"`
	Starred              int            `json:"starred"`
	Moved                map[string]int `json:"moved"`
	SkippedLowConfidence int            `json:"skipped_low_confidence"`
}

type SyncResult struct {
	TotalClassified int            `json:"total_classified"`
	CategoryCounts  map[string]int `json:"category_counts"`
	QueuedJobIDs    []string       `json:"queued_job_ids"`
	SkippedSeen     int            `json:"skipped_seen"`
	DurationMs      int64          `json:"duration_ms"`
}

type DynamicEmailRules struct {
	BlockedSenders      []string `json:"blocked_senders"`
	BlockedDomains      []string `json:"blocked_domains"`
	BlockedPhrases      []string `json:"blocked_phrases"`
	IrrelevantDomains   []string `json:"irrelevant_domains"`
	IrrelevantSenders   []string `json:"irrelevant_senders"`
	EventDomains        []string `json:"event_domains,omitempty"`
	InternalDomains     []string `json:"internal_domains,omitempty"`
	ProtectedSenders    []string `json:"protected_senders,omitempty"`
	ContactFormSenders  []string `json:"contact_form_senders,omitempty"`
	ContactFormSubjects []string `json:"contact_form_subjects,omitempty"`
}

type AccountConfig struct {
	AccountID       string `json:"accountId"`
	Email           string `json:"email"`
	SenderName      string `json:"senderName"`
	ImapHost        string `json:"imapHost"`
	ImapPort        int    `json:"imapPort"`
	ImapUseSSL      bool   `json:"imapUseSsl"`
	SmtpHost        string `json:"smtpHost"`
	SmtpPort        int    `json:"smtpPort"`
	SmtpUseStartTLS bool   `json:"smtpUseStartTls"`
	Username        string `json:"username"`
	Password        string `json:"password"`
	Provider        string `json:"provider,omitempty"`
	Label           string `json:"label,omitempty"`
}

type ClassifierOptions struct {
	Provider         string
	FallbackToOpenAI bool
	InstructionsFile string
	RulesFile        string
	ApplyLabels      bool
	MinConfidence    float64
	Jev              JevConfig
	OpenAI           OpenAIConfig
}

type JevConfig struct {
	BaseURL        string
	APIKey         string
	Model          string
	MaxConcurrency int
	Timeout        time.Duration
}

type OpenAIConfig struct {
	BaseURL        string
	APIKey         string
	Model          string
	BatchSize      int
	MaxConcurrency int
	Temperature    float64
	Timeout        time.Duration
}

// MailboxClient abstracts IMAP/SMTP mailbox operations so Ingestor and pipelines can be tested cleanly.
type MailboxClient interface {
	AccountID() string
	AccountInfo() AccountConfig
	EnsureStandardFolders(ctx context.Context) ([]string, error)
	LoadMessages(ctx context.Context, mailbox string, limit, offset int) ([]EmailMessage, error)
	ReadMessage(ctx context.Context, id string) (snippet, body string, err error)
	ApplyLabels(ctx context.Context, idToLabel map[string]string) (map[string]int, error)
	ModifyMessages(ctx context.Context, ids []string, addLabels, removeLabels []string) error
	MoveMessage(ctx context.Context, id, targetLogicalFolder, imapLabel string) error
	SendEmail(ctx context.Context, to, subject, body string) error
}

func boolPtr(v bool) *bool {
	return &v
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
