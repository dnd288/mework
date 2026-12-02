package mezonbot

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	mezon "github.com/quangledang23/mezon-sdk-go"

	"mework/internal/approval"
	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/engine"
)

type ApprovalStatus = approval.Status

const (
	ApprovalPending     = approval.Pending
	ApprovalExecuting   = approval.Executing
	ApprovalApproved    = approval.Approved
	ApprovalArchived    = email.StatusArchived
	ApprovalSpam        = email.StatusSpam
	ApprovalReworked    = approval.Reworked
	ApprovalDismissed   = approval.Dismissed
	ApprovalFailed      = approval.Failed
	ApprovalSending     = approval.Sending
	ApprovalArchiving   = email.StatusArchiving
	ApprovalMarkingSpam = email.StatusMarkingSpam
	ApprovalReworking   = approval.Reworking
)

// ErrApprovalConflict marks an action rejected by the approval state machine.
var ErrApprovalConflict = approval.ErrConflict

const (
	ButtonPrefixApprove = "pr:approve:"
	ButtonPrefixArchive = "pr:archive:"
	ButtonPrefixSpam    = "pr:spam:"
	ButtonPrefixRework  = "pr:rework:"
	ButtonPrefixDismiss = "pr:dismiss:"

	ColorPending   = "#71368A"
	ColorApproved  = "#00C853"
	ColorArchived  = "#00ACC1"
	ColorSpam      = "#FF6D00"
	ColorReworked  = "#2979FF"
	ColorDismissed = "#757575"
	ColorError     = "#FF1744"

	ButtonStylePrimary = 1
	ButtonStyleSuccess = 3
	ButtonStyleDanger  = 4

	// MaxMezonContentBytes keeps serialized ChannelMessageContent JSON safely
	// below Mezon/Nakama's ~4 KB WebSocket frame limit.
	MaxMezonContentBytes = 3200
	// MaxReplyChunkBytes limits each outbound reply chunk (leaving room for References).
	MaxReplyChunkBytes = 2400
)

type ApprovalRecord = approval.Record

// ChannelMessageContent matches the Mezon interactive message JSON structure.
type ChannelMessageContent struct {
	T          string                    `json:"t,omitempty"`
	Embed      []InteractiveMessageEmbed `json:"embed,omitempty"`
	Components []MessageActionRow        `json:"components,omitempty"`
}

type InteractiveMessageEmbed struct {
	Color       string       `json:"color,omitempty"`
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Fields      []EmbedField `json:"fields,omitempty"`
	Timestamp   string       `json:"timestamp,omitempty"`
	Footer      *EmbedFooter `json:"footer,omitempty"`
}

type EmbedField struct {
	Name   string             `json:"name"`
	Value  string             `json:"value"`
	Inline bool               `json:"inline,omitempty"`
	Inputs *EmbedInputWrapper `json:"inputs,omitempty"`
}

type EmbedInputWrapper struct {
	ID        string                `json:"id"`
	Type      int                   `json:"type"`
	Component EmbedTextInputDetails `json:"component"`
}

type EmbedTextInputDetails struct {
	Placeholder  string `json:"placeholder,omitempty"`
	Type         string `json:"type,omitempty"`
	Textarea     bool   `json:"textarea"`
	Required     bool   `json:"required"`
	Disabled     bool   `json:"disabled,omitempty"`
	DefaultValue string `json:"defaultValue,omitempty"`
}

type EmbedFooter struct {
	Text string `json:"text,omitempty"`
}

type MessageActionRow struct {
	Components []MessageComponent `json:"components"`
}

type MessageComponent struct {
	ID        string           `json:"id"`
	Type      int              `json:"type"`
	Component ComponentDetails `json:"component"`
}

type ComponentDetails struct {
	Label string `json:"label"`
	Style int    `json:"style"`
}

type ApprovalStore = approval.Store

func NewApprovalStore() *ApprovalStore {
	return approval.NewStore()
}

func requireApprovalStatus(rec *ApprovalRecord, allowed ...ApprovalStatus) error {
	return approval.RequireStatus(rec, allowed...)
}

// ParseEmailTriageOutput splits an email_triage agent output into Summary and DraftReply.
func ParseEmailTriageOutput(raw string) (summary string, draftReply string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	const sumTag = "===SUMMARY==="
	const draftTag = "===DRAFT_REPLY==="

	sumIdx := strings.Index(trimmed, sumTag)
	draftIdx := strings.Index(trimmed, draftTag)

	if sumIdx >= 0 && draftIdx > sumIdx {
		summary = strings.TrimSpace(trimmed[sumIdx+len(sumTag) : draftIdx])
		draftReply = strings.TrimSpace(trimmed[draftIdx+len(draftTag):])
		return summary, draftReply
	}
	if sumIdx >= 0 && draftIdx < 0 {
		summary = strings.TrimSpace(trimmed[sumIdx+len(sumTag):])
		return summary, ""
	}
	if draftIdx >= 0 {
		summary = strings.TrimSpace(trimmed[:draftIdx])
		draftReply = strings.TrimSpace(trimmed[draftIdx+len(draftTag):])
		return summary, draftReply
	}
	return trimmed, trimmed
}

var reLocalFileLink = regexp.MustCompile(`\[([^\]]+)\]\(file://[^)]+\)`)

func sanitizeLocalFileLinks(s string) string {
	return reLocalFileLink.ReplaceAllString(s, "`$1`")
}

func normalizePRVerdict(raw string) string {
	up := strings.ToUpper(strings.TrimSpace(raw))
	switch {
	case strings.Contains(up, "REQUEST_CHANGES") || strings.Contains(up, "CHANGES_REQUESTED"):
		return "REQUEST_CHANGES"
	case strings.Contains(up, "APPROVED_WITH_SUGGESTIONS") || strings.Contains(up, "APPROVE WITH SUGGESTIONS"):
		return "APPROVED_WITH_SUGGESTIONS"
	case strings.Contains(up, "APPROVED") || strings.Contains(up, "APPROVE"):
		return "APPROVED"
	case strings.Contains(up, "COMMENT"):
		return "COMMENT"
	default:
		return strings.TrimSpace(raw)
	}
}

func formatVerdictBadge(verdict string) string {
	switch normalizePRVerdict(verdict) {
	case "APPROVED":
		return "✅ APPROVED"
	case "APPROVED_WITH_SUGGESTIONS":
		return "🟡 APPROVED WITH SUGGESTIONS"
	case "REQUEST_CHANGES":
		return "🔴 REQUEST_CHANGES"
	case "COMMENT":
		return "💬 COMMENT"
	default:
		return strings.TrimSpace(verdict)
	}
}

// ParsePRReviewOutput extracts structured PR review sections when emitted by the agent.
func ParsePRReviewOutput(raw string) (summary, verdict, commentsOverview, replyDraft string) {
	cleaned := sanitizeLocalFileLinks(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", "", "", ""
	}

	tags := []string{"===PR_SUMMARY===", "===VERDICT===", "===COMMENTS_OVERVIEW===", "===MEZON_REPLY==="}
	type tagPos struct {
		tag string
		idx int
	}
	var found []tagPos
	for _, t := range tags {
		if idx := strings.Index(cleaned, t); idx >= 0 {
			found = append(found, tagPos{tag: t, idx: idx})
		}
	}
	if len(found) == 0 {
		return "", normalizePRVerdictFromFreeText(cleaned), "", ""
	}

	// Sort found positions in ascending order.
	for i := 0; i < len(found); i++ {
		for j := i + 1; j < len(found); j++ {
			if found[j].idx < found[i].idx {
				found[i], found[j] = found[j], found[i]
			}
		}
	}

	sections := make(map[string]string, len(found))
	for i, cur := range found {
		start := cur.idx + len(cur.tag)
		end := len(cleaned)
		if i+1 < len(found) {
			end = found[i+1].idx
		}
		sections[cur.tag] = strings.TrimSpace(cleaned[start:end])
	}

	summary = sections["===PR_SUMMARY==="]
	verdict = normalizePRVerdict(sections["===VERDICT==="])
	commentsOverview = sections["===COMMENTS_OVERVIEW==="]
	replyDraft = sections["===MEZON_REPLY==="]
	return summary, verdict, commentsOverview, replyDraft
}

func normalizePRVerdictFromFreeText(text string) string {
	up := strings.ToUpper(text)
	switch {
	case strings.Contains(up, "CHANGES_REQUESTED") || strings.Contains(up, "REQUEST_CHANGES"):
		return "REQUEST_CHANGES"
	case strings.Contains(up, "APPROVED_WITH_SUGGESTIONS"):
		return "APPROVED_WITH_SUGGESTIONS"
	case strings.Contains(up, "**APPROVED**") || strings.Contains(up, "VERDICT: APPROVED"):
		return "APPROVED"
	default:
		return ""
	}
}

// NewApprovalRecordFromJob creates an ApprovalRecord from a completed engine.Job.
func NewApprovalRecordFromJob(job engine.Job, result string, runErr error) *ApprovalRecord {
	status := ApprovalPending
	errMsg := ""
	if runErr != nil {
		status = ApprovalFailed
		errMsg = runErr.Error()
	}

	prNum := 0
	switch v := job.Payload["pr_number"].(type) {
	case int:
		prNum = v
	case float64:
		prNum = int(v)
	}

	emailSummary, emailDraft := "", ""
	prSummary, prVerdict, prCommentsOverview, prReplyDraft := "", "", "", ""
	if job.PipelineName == "email_triage" {
		emailSummary, emailDraft = ParseEmailTriageOutput(result)
	} else {
		prSummary, prVerdict, prCommentsOverview, prReplyDraft = ParsePRReviewOutput(result)
	}

	now := time.Now()
	rec := &ApprovalRecord{
		JobID:              job.ID,
		IdempotencyKey:     job.IdempotencyKey,
		PipelineName:       job.PipelineName,
		Status:             status,
		Payload:            job.Payload,
		ClanID:             strVal(job.Payload, "clan_id", "0"),
		ChannelID:          strVal(job.Payload, "channel_id", ""),
		ChannelLabel:       strVal(job.Payload, "channel_label", ""),
		MessageID:          strVal(job.Payload, "message_id", ""),
		SenderID:           strVal(job.Payload, "sender_id", ""),
		SenderName:         strVal(job.Payload, "sender_name", ""),
		Project:            strVal(job.Payload, "project", "default"),
		RepoPath:           strVal(job.Payload, "repo_path", ""),
		PRNumber:           prNum,
		Branch:             strVal(job.Payload, "branch", "HEAD"),
		PRURL:              strVal(job.Payload, "pr_url", ""),
		PRSummary:          prSummary,
		PRVerdict:          prVerdict,
		PRCommentsOverview: prCommentsOverview,
		PRReplyDraft:       prReplyDraft,

		EmailID:         strVal(job.Payload, "email_id", ""),
		EmailMessageID:  strVal(job.Payload, "email_message_id", ""),
		EmailCategory:   strVal(job.Payload, "category", ""),
		EmailPriority:   strVal(job.Payload, "priority", ""),
		EmailSubject:    strVal(job.Payload, "subject", ""),
		EmailFrom:       strVal(job.Payload, "from_display", ""),
		EmailReplyTo:    strVal(job.Payload, "reply_to", ""),
		EmailReason:     strVal(job.Payload, "reason", ""),
		EmailSummary:    emailSummary,
		EmailDraftReply: emailDraft,

		Result:    strings.TrimSpace(result),
		Error:     errMsg,
		CreatedAt: now,
		UpdatedAt: now,
	}
	EnrichApprovalRecord(rec, nil)
	return rec
}

// EnrichApprovalRecord populates domain-agnostic presentation fields (title, subtitle, badge,
// summary, draft_content, destination, external_url, metadata, actions) so Core HTTP and
// the Dashboard UI render any workflow uniformly without hardcoding plugin-specific fields.
func EnrichApprovalRecord(rec *ApprovalRecord, cfg *config.Config) {
	if rec == nil {
		return
	}
	rec.IsProcessing = approval.IsBusyStatus(rec.Status)

	switch rec.PipelineName {
	case "email_triage":
		cat := orDefault(rec.EmailCategory, "EMAIL")
		subj := orDefault(rec.EmailSubject, orDefault(rec.EmailID, rec.JobID))
		rec.Badge = "Email"
		rec.BadgeTone = "blue"
		rec.Title = subj
		rec.Subtitle = orDefault(rec.EmailReplyTo, orDefault(rec.EmailFrom, rec.JobID))
		rec.Summary = rec.EmailSummary
		rec.DraftContent = rec.EmailDraftReply
		reSubj := "Re: Your message"
		if strings.TrimSpace(rec.EmailSubject) != "" {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rec.EmailSubject)), "re:") {
				reSubj = strings.TrimSpace(rec.EmailSubject)
			} else {
				reSubj = "Re: " + strings.TrimSpace(rec.EmailSubject)
			}
		}
		rec.Destination = fmt.Sprintf("Email: %s\nSubject: %s", strings.TrimSpace(rec.EmailReplyTo), reSubj)
		rec.Metadata = map[string]any{
			"Email ID":   rec.EmailID,
			"Category":   cat,
			"Priority":   orDefault(rec.EmailPriority, "HIGH"),
			"From":       rec.EmailFrom,
			"Reply-To":   rec.EmailReplyTo,
			"Reason":     rec.EmailReason,
			"Message-ID": rec.EmailMessageID,
		}
		isEventFYI := strings.EqualFold(cat, "EVENT_NOTICE") && strings.TrimSpace(rec.EmailDraftReply) == ""
		actions := []approval.ActionButton{
			{
				ID:              "approve",
				Label:           "Duyệt & Gửi Email",
				Variant:         "primary",
				Confirm:         true,
				RequiresDraft:   true,
				AllowedStatuses: []ApprovalStatus{ApprovalPending},
			},
			{
				ID:              "archive",
				Label:           "Archive",
				Variant:         "secondary",
				AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalApproved, ApprovalFailed},
			},
			{
				ID:              "spam",
				Label:           "Báo Spam",
				Variant:         "danger",
				AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalApproved, ApprovalFailed},
			},
		}
		if !isEventFYI {
			reworkLabel := "Tạo Draft AI"
			if strings.TrimSpace(rec.EmailDraftReply) != "" {
				reworkLabel = "Soạn lại Draft"
			}
			actions = append(actions, approval.ActionButton{
				ID:              "rework",
				Label:           reworkLabel,
				Variant:         "secondary",
				AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
			})
		}
		actions = append(actions, approval.ActionButton{
			ID:              "dismiss",
			Label:           "Bỏ qua",
			Variant:         "secondary",
			AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
		})
		rec.Actions = actions

	case "slack_message":
		ch := orDefault(rec.ChannelLabel, orDefault(rec.ChannelID, "Slack"))
		preview := strings.TrimSpace(rec.SlackMessageText)
		if len([]rune(preview)) > 84 {
			preview = string([]rune(preview)[:84]) + "…"
		}
		rec.Badge = "Slack"
		rec.BadgeTone = "violet"
		if preview != "" {
			rec.Title = fmt.Sprintf("%s: %s", ch, preview)
		} else {
			rec.Title = fmt.Sprintf("%s · %s", ch, rec.JobID)
		}
		rec.Subtitle = orDefault(rec.SenderName, orDefault(rec.SenderID, ch))
		rec.Summary = rec.SlackMessageText
		rec.DraftContent = rec.Result
		rec.ExternalURL = rec.SlackPermalink
		rec.Destination = fmt.Sprintf("Slack channel: %s (%s)\nThread TS: %s",
			orDefault(rec.ChannelLabel, "N/A"), orDefault(rec.ChannelID, "N/A"), orDefault(rec.SlackThreadTS, orDefault(rec.MessageID, "root")))
		rec.Metadata = map[string]any{
			"Channel":   ch,
			"Sender":    rec.Subtitle,
			"Thread TS": orDefault(rec.SlackThreadTS, rec.MessageID),
		}
		rec.Actions = []approval.ActionButton{
			{
				ID:              "approve",
				Label:           "Gửi Thread Reply",
				Variant:         "primary",
				Confirm:         true,
				RequiresDraft:   true,
				AllowedStatuses: []ApprovalStatus{ApprovalPending},
			},
			{
				ID:              "dismiss",
				Label:           "Bỏ qua",
				Variant:         "secondary",
				AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
			},
		}

	case "pr_review":
		rec.Badge = "PR"
		rec.BadgeTone = "amber"
		rec.Title = orDefault(rec.PRURL, fmt.Sprintf("%s #%d", orDefault(rec.Project, "repo"), rec.PRNumber))
		rec.Subtitle = orDefault(rec.SenderName, orDefault(rec.ChannelLabel, rec.JobID))
		rec.Summary = rec.PRSummary
		draft := strings.TrimSpace(rec.PRReplyDraft)
		if draft == "" {
			draft = strings.TrimSpace(rec.Result)
		}
		rec.DraftContent = draft
		rec.ExternalURL = rec.PRURL
		msgStr := strings.TrimSpace(rec.MessageID)
		replyNote := "Gửi tin nhắn mới (không reply)"
		if msgStr != "" && msgStr != "0" {
			replyNote = "Reply message: " + msgStr
		}
		if cfg != nil && strings.TrimSpace(cfg.MezonSendCmd) != "" {
			replyNote = "Custom MEZON_SEND_CMD: " + strings.TrimSpace(cfg.MezonSendCmd)
		}
		rec.Destination = fmt.Sprintf("Mezon channel: %s (%s)\nClan: %s\n%s",
			orDefault(rec.ChannelLabel, "N/A"), orDefault(rec.ChannelID, "N/A"), orDefault(rec.ClanID, "0"), replyNote)
		rec.Metadata = map[string]any{
			"Project":  rec.Project,
			"Branch":   rec.Branch,
			"PR":       rec.PRNumber,
			"Verdict":  rec.PRVerdict,
			"Comments": rec.PRCommentsOverview,
			"Requester": rec.SenderName,
		}
		rec.Actions = []approval.ActionButton{
			{
				ID:              "approve",
				Label:           "Duyệt & Trả lời",
				Variant:         "primary",
				Confirm:         true,
				RequiresDraft:   true,
				AllowedStatuses: []ApprovalStatus{ApprovalPending},
			},
			{
				ID:              "rework",
				Label:           "Review lại",
				Variant:         "secondary",
				AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
			},
			{
				ID:              "dismiss",
				Label:           "Bỏ qua",
				Variant:         "secondary",
				AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
			},
		}

	default:
		if rec.Badge == "" {
			rec.Badge = orDefault(rec.PipelineName, "Workflow")
		}
		if rec.BadgeTone == "" {
			rec.BadgeTone = "neutral"
		}
		if rec.Title == "" {
			rec.Title = strVal(rec.Payload, "title", orDefault(rec.PipelineName, rec.JobID))
		}
		if rec.Subtitle == "" {
			rec.Subtitle = strVal(rec.Payload, "subtitle", orDefault(rec.SenderName, orDefault(rec.ChannelLabel, rec.JobID)))
		}
		if rec.Summary == "" {
			rec.Summary = strVal(rec.Payload, "summary", "")
		}
		if rec.DraftContent == "" {
			rec.DraftContent = strings.TrimSpace(rec.Result)
		}
		if rec.ExternalURL == "" {
			rec.ExternalURL = strVal(rec.Payload, "external_url", "")
		}
		if rec.Destination == "" {
			rec.Destination = strVal(rec.Payload, "destination", fmt.Sprintf("Pipeline: %s\nChannel: %s",
				orDefault(rec.PipelineName, "default"), orDefault(rec.ChannelID, "N/A")))
		}
		if len(rec.Actions) == 0 {
			rec.Actions = []approval.ActionButton{
				{
					ID:              "approve",
					Label:           "Phê duyệt & Gửi",
					Variant:         "primary",
					Confirm:         true,
					RequiresDraft:   true,
					AllowedStatuses: []ApprovalStatus{ApprovalPending},
				},
				{
					ID:              "rework",
					Label:           "Chạy lại",
					Variant:         "secondary",
					AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
				},
				{
					ID:              "dismiss",
					Label:           "Bỏ qua",
					Variant:         "secondary",
					AllowedStatuses: []ApprovalStatus{ApprovalPending, ApprovalFailed},
				},
			}
		}
	}
}

// BuildApprovalMessageContent builds the interactive Mezon message card for Bot 2,
// guaranteed to fit within MaxMezonContentBytes.
func BuildApprovalMessageContent(rec *ApprovalRecord, statusNote string) ChannelMessageContent {
	msgs := BuildApprovalMessages(rec, statusNote)
	if len(msgs) == 0 {
		return ChannelMessageContent{}
	}
	return msgs[len(msgs)-1]
}

// BuildApprovalMessages builds 1 or more Mezon messages for an approval record.
// If the full card fits within MaxMezonContentBytes, a single interactive card is returned;
// otherwise, full details are split across preceding embed messages followed by a compact interactive card.
func BuildApprovalMessages(rec *ApprovalRecord, statusNote string) []ChannelMessageContent {
	if rec.PipelineName == "email_triage" {
		return buildEmailApprovalMessages(rec, statusNote)
	}
	return buildPRApprovalMessages(rec, statusNote)
}

func buildEmailApprovalMessages(rec *ApprovalRecord, statusNote string) []ChannelMessageContent {
	color := ColorPending
	cat := orDefault(rec.EmailCategory, "EMAIL")
	subj := orDefault(rec.EmailSubject, "(No Subject)")
	isEventFYI := strings.EqualFold(cat, "EVENT_NOTICE") && rec.EmailDraftReply == ""
	title := fmt.Sprintf("📧 [%s] %s", cat, subj)
	if isEventFYI {
		title = fmt.Sprintf("📢 [FYI] %s", subj)
	}

	showSendBtn := false
	showArchiveBtn := false
	showSpamBtn := false
	showReworkBtn := false
	showDismissBtn := false

	switch rec.Status {
	case ApprovalPending:
		color = ColorPending
		showSendBtn = rec.EmailReplyTo != "" && rec.EmailDraftReply != ""
		showArchiveBtn = rec.EmailID != ""
		showSpamBtn = rec.EmailID != ""
		showReworkBtn = !isEventFYI
		showDismissBtn = true
	case ApprovalSending, ApprovalArchiving, ApprovalMarkingSpam, ApprovalReworking:
		title = fmt.Sprintf("[%s] %s", rec.Status, subj)
	case ApprovalApproved:
		color = ColorApproved
		title = fmt.Sprintf("✅ [Sent Email Reply] %s", subj)
		showArchiveBtn = rec.EmailID != ""
		showSpamBtn = rec.EmailID != ""
	case ApprovalArchived:
		color = ColorArchived
		title = fmt.Sprintf("📦 [Archived] %s", subj)
	case ApprovalSpam:
		color = ColorSpam
		title = fmt.Sprintf("🚫 [Marked as Spam] %s", subj)
	case ApprovalReworked:
		color = ColorReworked
		if rec.EmailDraftReply == "" {
			title = fmt.Sprintf("🤖 [Generating Draft] %s", subj)
		} else {
			title = fmt.Sprintf("🔄 [Reworking Draft] %s", subj)
		}
	case ApprovalDismissed:
		color = ColorDismissed
		title = fmt.Sprintf("🗑️ [Dismissed] %s", subj)
	case ApprovalFailed:
		color = ColorError
		title = fmt.Sprintf("❌ [Failed Email Triage] %s", subj)
		showArchiveBtn = rec.EmailID != ""
		showSpamBtn = rec.EmailID != ""
		showReworkBtn = !isEventFYI
		showDismissBtn = true
	}

	var bodyParts []string
	if statusNote != "" {
		bodyParts = append(bodyParts, statusNote)
	}
	var detailParts []string
	if rec.EmailSummary != "" {
		part := "📌 Tóm tắt:\n" + rec.EmailSummary
		bodyParts = append(bodyParts, part)
		detailParts = append(detailParts, part)
	}
	if rec.EmailDraftReply != "" {
		part := "✍️ Draft Reply (gửi qua SMTP khi bấm Approve):\n" + rec.EmailDraftReply
		bodyParts = append(bodyParts, part)
		detailParts = append(detailParts, part)
	} else if rec.Result != "" && rec.EmailSummary == "" {
		bodyParts = append(bodyParts, rec.Result)
		detailParts = append(detailParts, rec.Result)
	}
	if rec.Error != "" {
		errPart := "Error: " + rec.Error
		bodyParts = append(bodyParts, errPart)
		detailParts = append(detailParts, errPart)
	}

	fields := []EmbedField{
		{Name: "From", Value: orDefault(rec.EmailFrom, "Unknown")},
		{Name: "Reply-To", Value: orDefault(rec.EmailReplyTo, "N/A")},
		{Name: "Category / Reason", Value: fmt.Sprintf("%s (%s) — %s", cat, orDefault(rec.EmailPriority, "HIGH"), orDefault(rec.EmailReason, "N/A"))},
		{Name: "Status", Value: fmt.Sprintf("%s (ID: %s)", rec.Status, orDefault(rec.EmailID, "N/A"))},
	}

	var buttons []MessageComponent
	if showSendBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixApprove + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "📤 Approve & Send Email",
				Style: ButtonStyleSuccess,
			},
		})
	}
	if showArchiveBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixArchive + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "📦 Archive",
				Style: ButtonStylePrimary,
			},
		})
	}
	if showSpamBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixSpam + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "🚫 Mark Spam",
				Style: ButtonStyleDanger,
			},
		})
	}
	if showReworkBtn {
		reworkLabel := "✍️ Tạo Draft Reply"
		reworkStyle := ButtonStyleSuccess
		if rec.EmailDraftReply != "" {
			reworkLabel = "🔄 Soạn lại Draft"
			reworkStyle = ButtonStylePrimary
		}
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixRework + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: reworkLabel,
				Style: reworkStyle,
			},
		})
	}
	if showDismissBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixDismiss + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "❌ Dismiss",
				Style: ButtonStyleDanger,
			},
		})
	}

	var actionRows []MessageActionRow
	if len(buttons) > 0 {
		actionRows = []MessageActionRow{{Components: buttons}}
	}

	footerText := fmt.Sprintf("Job: %s • Mail Assistant", rec.JobID)
	makeCard := func(desc string, cardFields []EmbedField) ChannelMessageContent {
		return ChannelMessageContent{
			Embed: []InteractiveMessageEmbed{
				{
					Color:       color,
					Title:       title,
					Description: desc,
					Fields:      cardFields,
					Timestamp:   rec.UpdatedAt.Format(time.RFC3339),
					Footer:      &EmbedFooter{Text: footerText},
				},
			},
			Components: actionRows,
		}
	}

	singleCard := makeCard(strings.Join(bodyParts, "\n\n"), fields)
	if contentJSONBytes(singleCard) <= MaxMezonContentBytes {
		return []ChannelMessageContent{singleCard}
	}

	var compactParts []string
	if statusNote != "" {
		compactParts = append(compactParts, statusNote)
	}
	compactParts = append(compactParts, "📄 Nội dung chi tiết email đã được gửi ở tin nhắn phía trên.")
	if rec.Error != "" {
		compactParts = append(compactParts, "Error: "+rec.Error)
	}
	actionCard := makeCard(strings.Join(compactParts, "\n\n"), fields)
	fitCardWithinLimit(&actionCard, MaxMezonContentBytes)

	detailMsgs := splitDetailEmbeds(fmt.Sprintf("[%s] %s", cat, subj), color, footerText, strings.Join(detailParts, "\n\n"), rec.UpdatedAt)
	return append(detailMsgs, actionCard)
}

func buildPRApprovalMessages(rec *ApprovalRecord, statusNote string) []ChannelMessageContent {
	color := ColorPending
	requester := orDefault(strVal(rec.Payload, "sender_username", rec.SenderName), "unknown")
	chDisplay := strings.TrimPrefix(orDefault(rec.ChannelLabel, rec.ChannelID), "#")
	baseTitle := fmt.Sprintf("PR Review Request from %s at #%s", requester, chDisplay)
	title := baseTitle
	showApproveBtn := false
	showReworkBtn := false
	showDismissBtn := false

	switch rec.Status {
	case ApprovalPending:
		color = ColorPending
		showApproveBtn = true
		showReworkBtn = true
		showDismissBtn = true
	case ApprovalSending, ApprovalArchiving, ApprovalReworking:
		title = fmt.Sprintf("[%s] %s", rec.Status, baseTitle)
	case ApprovalApproved:
		color = ColorApproved
		title = fmt.Sprintf("✅ [Đã trả lời] %s", baseTitle)
	case ApprovalReworked:
		color = ColorReworked
		title = fmt.Sprintf("🔄 [Đang làm lại review] %s", baseTitle)
	case ApprovalDismissed:
		color = ColorDismissed
		title = fmt.Sprintf("🚫 [Đã Ignore] %s", baseTitle)
	case ApprovalFailed:
		color = ColorError
		title = fmt.Sprintf("❌ [Lỗi review] %s", baseTitle)
		showReworkBtn = true
		showDismissBtn = true
	}

	var bodyParts []string
	if statusNote != "" {
		bodyParts = append(bodyParts, statusNote)
	}
	var detailParts []string
	if rec.PRSummary != "" || rec.PRCommentsOverview != "" || rec.PRVerdict != "" {
		if rec.PRSummary != "" {
			part := "📌 Tóm tắt PR:\n" + rec.PRSummary
			bodyParts = append(bodyParts, part)
			detailParts = append(detailParts, part)
		}
		if rec.PRVerdict != "" {
			part := "⚖️ Kết luận (Verdict): " + formatVerdictBadge(rec.PRVerdict)
			bodyParts = append(bodyParts, part)
			detailParts = append(detailParts, part)
		}
		if rec.PRCommentsOverview != "" {
			part := "💬 Tổng quan Comments:\n" + rec.PRCommentsOverview
			bodyParts = append(bodyParts, part)
			detailParts = append(detailParts, part)
		}
	} else if rec.Result != "" {
		sanitized := sanitizeLocalFileLinks(rec.Result)
		bodyParts = append(bodyParts, sanitized)
		detailParts = append(detailParts, sanitized)
	}
	if rec.Error != "" {
		errPart := "Error: " + rec.Error
		bodyParts = append(bodyParts, errPart)
		detailParts = append(detailParts, errPart)
	}

	baseFields := []EmbedField{
		{Name: "Project / PR", Value: fmt.Sprintf("%s #%d (branch: %s)", rec.Project, rec.PRNumber, rec.Branch), Inline: true},
		{Name: "Status", Value: string(rec.Status), Inline: true},
	}
	if rec.PRVerdict != "" {
		baseFields = append(baseFields, EmbedField{Name: "Verdict", Value: formatVerdictBadge(rec.PRVerdict), Inline: true})
	}
	if rec.PRURL != "" {
		baseFields = append(baseFields, EmbedField{Name: "PR Link", Value: rec.PRURL})
	}

	defaultReply, replyErr := FormatPRReplyText(nil, rec)
	buildFieldsWithReply := func(replyLimit int) []EmbedField {
		f := append([]EmbedField(nil), baseFields...)
		if replyErr == nil && defaultReply != "" {
			val := defaultReply
			if replyLimit > 0 {
				val = truncateUTF16Safe(defaultReply, replyLimit)
			}
			if rec.Status == ApprovalPending {
				f = append(f, EmbedField{
					Name:  "✏️ Nội dung reply (có thể chỉnh sửa trước khi bấm gửi)",
					Value: "",
					Inputs: &EmbedInputWrapper{
						ID:   "reply_content",
						Type: 3,
						Component: EmbedTextInputDetails{
							Placeholder:  "Nhập nội dung reply...",
							Type:         "text",
							Textarea:     true,
							Required:     false,
							DefaultValue: val,
						},
					},
				})
			} else if rec.Status == ApprovalApproved {
				f = append(f, EmbedField{
					Name:  "✉️ Nội dung đã gửi",
					Value: val,
				})
			}
		}
		return f
	}

	var actionRows []MessageActionRow
	var buttons []MessageComponent
	if showApproveBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixApprove + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "💬 Trả lời người request",
				Style: ButtonStyleSuccess,
			},
		})
	}
	if showDismissBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixDismiss + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "🚫 Ignore",
				Style: ButtonStyleDanger,
			},
		})
	}
	if showReworkBtn {
		buttons = append(buttons, MessageComponent{
			ID:   ButtonPrefixRework + rec.JobID,
			Type: 1,
			Component: ComponentDetails{
				Label: "🔄 Làm lại",
				Style: ButtonStylePrimary,
			},
		})
	}
	if len(buttons) > 0 {
		actionRows = []MessageActionRow{{Components: buttons}}
	}

	footerText := fmt.Sprintf("Job: %s • Mework", rec.JobID)
	makeCard := func(desc string, cardFields []EmbedField) ChannelMessageContent {
		return ChannelMessageContent{
			Embed: []InteractiveMessageEmbed{
				{
					Color:       color,
					Title:       title,
					Description: desc,
					Fields:      cardFields,
					Timestamp:   rec.UpdatedAt.Format(time.RFC3339),
					Footer:      &EmbedFooter{Text: footerText},
				},
			},
			Components: actionRows,
		}
	}

	singleLimit := 1500
	if rec.Status == ApprovalApproved {
		singleLimit = 900
	}
	singleCard := makeCard(strings.Join(bodyParts, "\n\n"), buildFieldsWithReply(singleLimit))
	if contentJSONBytes(singleCard) <= MaxMezonContentBytes {
		return []ChannelMessageContent{singleCard}
	}

	// Card exceeds MaxMezonContentBytes: send full details in split embed message(s) first,
	// then a compact interactive action card that strictly fits within MaxMezonContentBytes.
	var compactParts []string
	if statusNote != "" {
		compactParts = append(compactParts, statusNote)
	}
	if rec.PRVerdict != "" {
		compactParts = append(compactParts, "⚖️ Kết luận (Verdict): "+formatVerdictBadge(rec.PRVerdict))
	}
	compactParts = append(compactParts, "📄 Nội dung chi tiết đầy đủ đã được gửi ở tin nhắn phía trên.")
	if rec.Error != "" {
		compactParts = append(compactParts, "Error: "+rec.Error)
	}
	actionCard := makeCard(strings.Join(compactParts, "\n\n"), buildFieldsWithReply(0))
	draftWasTrimmedOnCard := fitCardWithinLimit(&actionCard, MaxMezonContentBytes)

	if draftWasTrimmedOnCard && replyErr == nil && defaultReply != "" {
		detailParts = append(detailParts, "✍️ Nội dung reply đầy đủ:\n"+defaultReply)
	}
	detailMsgs := splitDetailEmbeds(baseTitle, color, footerText, strings.Join(detailParts, "\n\n"), rec.UpdatedAt)
	return append(detailMsgs, actionCard)
}

func fitCardWithinLimit(card *ChannelMessageContent, maxBytes int) bool {
	if card == nil || len(card.Embed) == 0 {
		return false
	}
	draftTrimmed := false
	for iter := 0; iter < 12 && contentJSONBytes(*card) > maxBytes; iter++ {
		emb := &card.Embed[0]
		shrank := false
		if len(emb.Fields) > 0 {
			last := &emb.Fields[len(emb.Fields)-1]
			if last.Inputs != nil && len(last.Inputs.Component.DefaultValue) > 120 {
				target := len(last.Inputs.Component.DefaultValue) * 70 / 100
				if target < 80 {
					target = 80
				}
				last.Inputs.Component.DefaultValue = truncateUTF8Bytes(last.Inputs.Component.DefaultValue, target)
				draftTrimmed = true
				shrank = true
			} else if len(last.Value) > 120 && strings.HasPrefix(last.Name, "✉️") {
				target := len(last.Value) * 70 / 100
				if target < 80 {
					target = 80
				}
				last.Value = truncateUTF8Bytes(last.Value, target)
				shrank = true
			}
		}
		if !shrank && len(emb.Description) > 120 {
			target := len(emb.Description) * 70 / 100
			if target < 80 {
				target = 80
			}
			emb.Description = truncateUTF8Bytes(emb.Description, target)
			shrank = true
		}
		if !shrank {
			break
		}
	}
	return draftTrimmed
}

func splitDetailEmbeds(titleBase, color, footerText, detailText string, ts time.Time) []ChannelMessageContent {
	detailText = strings.TrimSpace(detailText)
	if detailText == "" {
		return nil
	}
	probeTitle := fmt.Sprintf("📋 [Chi tiết 99/99] %s", titleBase)
	base := ChannelMessageContent{
		Embed: []InteractiveMessageEmbed{
			{
				Color:       color,
				Title:       probeTitle,
				Description: "",
				Timestamp:   ts.Format(time.RFC3339),
				Footer:      &EmbedFooter{Text: footerText},
			},
		},
	}
	budget := MaxMezonContentBytes - contentJSONBytes(base) - 200
	if budget < 400 {
		budget = 400
	}

	var msgs []ChannelMessageContent
	for attempt := 0; attempt < 6; attempt++ {
		chunks := SplitTextByMaxBytes(detailText, budget)
		msgs = make([]ChannelMessageContent, 0, len(chunks))
		maxSeen := 0
		for i, chunk := range chunks {
			title := fmt.Sprintf("📋 [Chi tiết] %s", titleBase)
			if len(chunks) > 1 {
				title = fmt.Sprintf("📋 [Chi tiết %d/%d] %s", i+1, len(chunks), titleBase)
			}
			m := ChannelMessageContent{
				Embed: []InteractiveMessageEmbed{
					{
						Color:       color,
						Title:       title,
						Description: chunk,
						Timestamp:   ts.Format(time.RFC3339),
						Footer:      &EmbedFooter{Text: footerText},
					},
				},
			}
			if n := contentJSONBytes(m); n > maxSeen {
				maxSeen = n
			}
			msgs = append(msgs, m)
		}
		if maxSeen <= MaxMezonContentBytes {
			return msgs
		}
		nextBudget := budget * 75 / 100
		if nextBudget >= budget {
			nextBudget = budget - 100
		}
		if nextBudget < 200 {
			break
		}
		budget = nextBudget
	}

	for i := range msgs {
		for len(msgs[i].Embed) > 0 && contentJSONBytes(msgs[i]) > MaxMezonContentBytes {
			desc := msgs[i].Embed[0].Description
			if len(desc) <= 100 {
				break
			}
			msgs[i].Embed[0].Description = truncateUTF8Bytes(desc, len(desc)*75/100)
		}
	}
	return msgs
}

func contentJSONBytes(c ChannelMessageContent) int {
	b, err := json.Marshal(c)
	if err != nil {
		return 0
	}
	return len(b)
}

// SplitTextByMaxBytes splits text into UTF-8 byte-bounded chunks without breaking runes,
// preferring paragraph (\n\n), line (\n), and word boundaries.
func SplitTextByMaxBytes(text string, maxBytes int) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if maxBytes <= 0 || len(text) <= maxBytes {
		return []string{text}
	}

	var chunks []string
	rem := text
	for len(rem) > 0 {
		rem = strings.TrimLeft(rem, "\n")
		if rem == "" {
			break
		}
		if len(rem) <= maxBytes {
			if trimmed := strings.TrimRight(rem, "\n"); strings.TrimSpace(trimmed) != "" {
				chunks = append(chunks, trimmed)
			}
			break
		}

		limit := maxBytes
		for limit > 0 && !utf8.RuneStart(rem[limit]) {
			limit--
		}
		if limit == 0 {
			_, sz := utf8.DecodeRuneInString(rem)
			limit = sz
		}

		window := rem[:limit]
		splitAt := limit
		if idx := strings.LastIndex(window, "\n\n"); idx >= limit/2 {
			splitAt = idx
		} else if idx := strings.LastIndex(window, "\n"); idx >= limit/3 {
			splitAt = idx
		} else if idx := strings.LastIndex(window, " "); idx >= limit/2 {
			splitAt = idx
		}

		chunk := strings.TrimRight(rem[:splitAt], "\n")
		if strings.TrimSpace(chunk) != "" {
			chunks = append(chunks, chunk)
		}
		rem = rem[splitAt:]
		if strings.HasPrefix(rem, " ") {
			rem = rem[1:]
		}
	}
	return chunks
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "..."
	if maxBytes <= len(suffix) {
		return ""
	}
	limit := maxBytes - len(suffix)
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	trimmed := strings.TrimRight(s[:limit], " \n\r\t")
	if trimmed == "" {
		return s[:limit] + suffix
	}
	return trimmed + suffix
}

// FormatPRReplyText renders the outbound PR review reply (or generic Mezon reply for custom pipelines).
func FormatPRReplyText(cfg *config.Config, rec *ApprovalRecord) (string, error) {
	if draft := strings.TrimSpace(rec.PRReplyDraft); draft != "" {
		return truncateUTF16Safe(sanitizeLocalFileLinks(draft), 3800), nil
	}
	if rec.PipelineName != "" && rec.PipelineName != "pr_review" && rec.PRNumber == 0 && rec.PRURL == "" {
		if draft := strings.TrimSpace(rec.DraftContent); draft != "" {
			return truncateUTF16Safe(sanitizeLocalFileLinks(draft), 3800), nil
		}
		rawResult := sanitizeLocalFileLinks(strings.TrimSpace(rec.Result))
		if rawResult == "" {
			return "", fmt.Errorf("empty reply content")
		}
		return truncateUTF16Safe(rawResult, 3800), nil
	}

	rawResult := sanitizeLocalFileLinks(strings.TrimSpace(rec.Result))
	if rawResult == "" {
		return "", fmt.Errorf("empty review result to reply")
	}

	replyText := rawResult
	if !strings.HasPrefix(strings.ToLower(replyText), "pr ") && !strings.HasPrefix(strings.ToLower(replyText), "✅ pr") {
		tpl := ""
		if cfg != nil {
			tpl = strings.TrimSpace(cfg.PRReplyTemplate)
		}
		if tpl != "" && strings.Contains(tpl, "{{result}}") {
			replyText = strings.ReplaceAll(tpl, "{{result}}", rawResult)
			replyText = strings.ReplaceAll(replyText, "{{pr_url}}", rec.PRURL)
		} else {
			replyText = fmt.Sprintf("PR này đã được review, kết quả:\n%s", rawResult)
		}
	}
	return truncateUTF16Safe(replyText, 3800), nil
}

// ReplyViaMezonCLI uses the local `mezon` desktop CLI (`mezon mcp call reply_to_message`)
// to post the approved PR review directly from the human user's Mezon session.
func ReplyViaMezonCLI(ctx context.Context, cfg *config.Config, rec *ApprovalRecord) (string, error) {
	replyText, err := FormatPRReplyText(cfg, rec)
	if err != nil {
		return "", err
	}

	if cfg != nil && cfg.MezonSendCmd != "" {
		callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		out, err := config.SendCmd(callCtx, cfg.MezonSendCmd, rec.ChannelID, replyText).CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("custom MEZON_SEND_CMD failed (%s): %w", strings.TrimSpace(string(out)), err)
		}
		return strings.TrimSpace(string(out)), nil
	}

	cliBin := "mezon"
	if cfg != nil && cfg.MezonCLIBin != "" {
		cliBin = cfg.MezonCLIBin
	}

	if rec.ChannelID == "" {
		return "", fmt.Errorf("missing trigger channel_id in job payload")
	}
	clanID := rec.ClanID
	if clanID == "" {
		clanID = "0"
	}

	toolName := "send_message"
	argsMap := map[string]any{
		"clan_id":    clanID,
		"channel_id": rec.ChannelID,
		"content":    replyText,
	}
	if isNumericID(rec.MessageID) {
		toolName = "reply_to_message"
		argsMap["message_id"] = rec.MessageID
	}

	argsJSON, err := json.Marshal(argsMap)
	if err != nil {
		return "", fmt.Errorf("marshal mcp tool args: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(callCtx, cliBin, "mcp", "call", toolName, "--args", string(argsJSON))
	out, err := cmd.CombinedOutput()
	outStr := strings.TrimSpace(string(out))
	if err != nil {
		return outStr, fmt.Errorf("mezon mcp call %s failed (%s): %w", toolName, outStr, err)
	}
	return outStr, nil
}

func isNumericID(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func truncateUTF16Safe(s string, maxUnits int) string {
	if mezon.UTF16Len(s) <= maxUnits {
		return s
	}
	runes := []rune(s)
	for len(runes) > 0 && mezon.UTF16Len(string(runes)) > maxUnits-20 {
		step := len(runes) / 10
		if step < 1 {
			step = 1
		}
		runes = runes[:len(runes)-step]
	}
	return strings.TrimSpace(string(runes)) + "\n...(truncated)"
}

func strVal(m map[string]any, key, fallback string) string {
	if m == nil {
		return fallback
	}
	if v, ok := m[key]; ok && v != nil {
		s := strings.TrimSpace(fmt.Sprintf("%v", v))
		if s != "" {
			return s
		}
	}
	return fallback
}

func orDefault(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}
