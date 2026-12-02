package email

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	spamMarkers = []string{
		"mostbet",
		"pinco",
		"olymp",
		"casino",
		"velora-casino",
		"sportbonustop",
		"казино",
		"бонус",
		"ставк",
		"фриспин",
		"зеркало",
		"слот",
		"промокод",
	}

	contactFormSpamPhrases = []string{
		"i would like more information. please contact me by email",
		"vietnam software outsourcing",
	}

	spoofPhishTriggers = []string{
		"password",
		"expire",
		"quota exceeded",
		"account termination",
		"cpanel",
		"pending message",
		"please confirm to continue",
		"quarantine",
		"webmail",
	}

	securityTransactionalSenders = map[string]bool{
		"admin@mezon.ai":               true,
		"noreply@id.atlassian.com":     true,
		"no-reply@accounts.google.com": true,
		"no-reply@dropbox.com":         true,
	}

	reAlphanumericOnly = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	reCyrillicRun      = regexp.MustCompile(`[А-Яа-яЁё]{4,}`)
)

// DefaultDynamicRules returns the built-in deterministic prefilter rules fallback.
func DefaultDynamicRules() DynamicEmailRules {
	return DynamicEmailRules{
		IrrelevantSenders: []string{"test@example.com"},
	}
}

// LoadRules reads DynamicEmailRules from rulesFile, returning safe defaults if missing or unreadable.
func LoadRules(rulesFile string) DynamicEmailRules {
	rulesFile = strings.TrimSpace(rulesFile)
	if rulesFile == "" {
		return DefaultDynamicRules()
	}
	raw, err := os.ReadFile(rulesFile)
	if err != nil {
		return DefaultDynamicRules()
	}
	var loaded DynamicEmailRules
	if err := json.Unmarshal(raw, &loaded); err != nil {
		log.Printf("[EmailRules] warn: failed to parse %s: %v", rulesFile, err)
		return DefaultDynamicRules()
	}
	if len(loaded.IrrelevantSenders) == 0 {
		loaded.IrrelevantSenders = []string{"test@example.com"}
	}
	return loaded
}

// AppendBlockedSender adds rawSender to blocked_senders in rulesFile unless it is protected or internal.
func AppendBlockedSender(rulesFile, rawSender string) bool {
	rulesFile = strings.TrimSpace(rulesFile)
	if rulesFile == "" {
		return false
	}
	clean := strings.ToLower(strings.TrimSpace(rawSender))
	if clean == "" || !strings.Contains(clean, "@") {
		return false
	}
	rules := LoadRules(rulesFile)
	for _, s := range rules.ProtectedSenders {
		if strings.EqualFold(strings.TrimSpace(s), clean) {
			return false
		}
	}
	if len(rules.InternalDomains) > 0 && matchesSenderOrDomain(clean, nil, rules.InternalDomains) {
		return false
	}
	for _, existing := range rules.BlockedSenders {
		if strings.EqualFold(strings.TrimSpace(existing), clean) {
			return true
		}
	}
	rules.BlockedSenders = append(rules.BlockedSenders, clean)

	if dir := filepath.Dir(rulesFile); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return false
		}
	}
	data, err := json.MarshalIndent(rules, "", "  ")
	if err != nil {
		return false
	}
	return os.WriteFile(rulesFile, data, 0644) == nil
}

// ClassifyDeterministic runs zero-token deterministic email prefilter rules.
func ClassifyDeterministic(msg EmailMessage, rules DynamicEmailRules) *ClassifiedEmail {
	fEmail := strings.ToLower(strings.TrimSpace(msg.FromEmail))
	var cfEmail, cfMsg, cfName string
	if msg.ContactForm != nil {
		cfEmail = strings.ToLower(strings.TrimSpace(msg.ContactForm.Email))
		cfMsg = strings.TrimSpace(norm.NFC.String(msg.ContactForm.Message))
		cfName = strings.TrimSpace(msg.ContactForm.SenderName)
	}
	effectiveSender := fEmail
	if cfEmail != "" {
		effectiveSender = cfEmail
	}

	subjNorm := strings.ToLower(norm.NFC.String(msg.Subject))
	bodyNorm := strings.ToLower(norm.NFC.String(msg.BodyText))
	cfMsgLower := strings.ToLower(cfMsg)
	fromNameNorm := strings.ToLower(norm.NFC.String(msg.FromName))
	allTextLower := subjNorm + "\n" + bodyNorm + "\n" + cfMsgLower

	// 0. Dynamic user blocklist (senders, domains, blocked phrases)
	if matchesSenderOrDomain(effectiveSender, rules.BlockedSenders, rules.BlockedDomains) ||
		matchesSenderOrDomain(fEmail, rules.BlockedSenders, rules.BlockedDomains) {
		return buildRuleResult(msg, "SPAM_BOT", 0.99, "Người gửi nằm trong danh sách chặn (email-rules.json)", false)
	}
	for _, phrase := range rules.BlockedPhrases {
		p := strings.ToLower(strings.TrimSpace(phrase))
		if len(p) >= 6 && strings.Contains(allTextLower, p) {
			return buildRuleResult(msg, "SPAM_BOT", 0.99, fmt.Sprintf("Khớp cụm từ spam đã chặn (%s)", truncateRunes(p, 36)), false)
		}
	}

	// 1. Dynamic irrelevant senders/domains
	if matchesSenderOrDomain(fEmail, rules.IrrelevantSenders, nil) ||
		matchesSenderOrDomain(effectiveSender, rules.IrrelevantSenders, nil) {
		return buildRuleResult(msg, "IRRELEVANT_ADMIN", 0.99, "Email thuộc danh sách irrelevant_senders (bỏ qua)", false)
	}
	if matchesSenderOrDomain(fEmail, nil, rules.IrrelevantDomains) ||
		matchesSenderOrDomain(effectiveSender, nil, rules.IrrelevantDomains) {
		return buildRuleResult(msg, "IRRELEVANT_ADMIN", 0.99, "Email thuộc domain bỏ qua (irrelevant_domains)", false)
	}

	// 2. OT requests / confirmations sent to sales@ / info@ -> Irrelevant admin
	isOtSubject := strings.Contains(subjNorm, "[ot]") ||
		strings.Contains(subjNorm, "xác nhận ot") ||
		strings.Contains(subjNorm, "ot dự án") ||
		strings.Contains(subjNorm, "ot request") ||
		strings.Contains(subjNorm, "đăng ký ot")
	sentToSalesOrInfo := false
	for _, t := range msg.ToEmails {
		tl := strings.ToLower(t)
		if strings.HasPrefix(tl, "sales@") || strings.HasPrefix(tl, "info@") {
			sentToSalesOrInfo = true
			break
		}
	}
	if isOtSubject && (sentToSalesOrInfo || strings.HasPrefix(subjNorm, "[ot]")) {
		return buildRuleResult(msg, "IRRELEVANT_ADMIN", 0.98, "Thư xác nhận/yêu cầu OT gửi vào sales/info — bỏ qua", false)
	}

	// 3. Configured event/newsletter domains -> Notify FYI, no reply needed
	if isDomainMatch(fEmail, rules.EventDomains) {
		return buildRuleResult(msg, "EVENT_NOTICE", 0.98, "Thông báo / thư mời sự kiện (FYI — không cần trả lời)", false)
	}

	// 4. Spoofed internal / Webmail / Roundcube / cPanel phishing
	if strings.Contains(fromNameNorm, "roundcube") ||
		strings.Contains(fromNameNorm, "cpanel") ||
		(strings.Contains(subjNorm, "webmail") && strings.Contains(subjNorm, "upgrade")) {
		return buildRuleResult(msg, "PHISHING_SCAM", 0.99, fmt.Sprintf("Giả mạo Webmail/Roundcube/cPanel (%s)", truncateRunes(msg.FromName, 28)), false)
	}
	if len(rules.InternalDomains) > 0 && isDomainMatch(fEmail, rules.InternalDomains) {
		rp := strings.ToLower(strings.TrimSpace(msg.ReturnPath))
		if rp != "" && !matchesSenderOrDomain(rp, nil, rules.InternalDomains) && !strings.Contains(rp, "amazonses.com") && containsAny(allTextLower, spoofPhishTriggers) {
			return buildRuleResult(msg, "PHISHING_SCAM", 0.99, fmt.Sprintf("Giả mạo %s với Return-Path lạ (%s)", fEmail, truncateRunes(rp, 32)), false)
		}
	}

	// 5. Website Contact Form (configured senders/subjects or parsed ContactForm)
	isContactForm := msg.ContactForm != nil || matchesSenderOrDomain(fEmail, rules.ContactFormSenders, nil)
	if !isContactForm {
		for _, sub := range rules.ContactFormSubjects {
			s := strings.ToLower(strings.TrimSpace(sub))
			if s != "" && strings.Contains(subjNorm, s) {
				isContactForm = true
				break
			}
		}
	}
	if isContactForm {
		if cfEmail == "test@example.com" || cfMsgLower == "hello baseline" {
			return buildRuleResult(msg, "IRRELEVANT_ADMIN", 0.99, "Email kiểm thử kỹ thuật form website (test@example.com)", false)
		}
		if len(cfMsg) >= 10 &&
			!strings.Contains(cfMsg, " ") &&
			!strings.Contains(cfMsg, "\n") &&
			reAlphanumericOnly.MatchString(cfMsg) &&
			hasMixedCaseAfterFirst(cfMsg) {
			return buildRuleResult(msg, "SPAM_BOT", 0.99, fmt.Sprintf("Bot spam form: chuỗi ngẫu nhiên (%s)", truncateRunes(cfMsg, 22)), false)
		}
		combinedCf := strings.ToLower(cfName + " " + cfEmail + " " + cfMsg)
		if containsAny(combinedCf, spamMarkers) || reCyrillicRun.MatchString(cfMsg) || strings.ContainsRune(cfMsg, 'Ð') {
			return buildRuleResult(msg, "SPAM_BOT", 0.99, fmt.Sprintf("Bot spam tiếng Nga / casino qua form (%s)", cfName), false)
		}
		if containsAny(cfMsgLower, contactFormSpamPhrases) {
			return buildRuleResult(msg, "SPAM_BOT", 0.99, fmt.Sprintf("Bot spam form (mẫu tiếng Anh tự động: %s)", truncateRunes(cfName, 24)), false)
		}
		return nil
	}

	// 6. Microsoft Teams & Azure DevOps automated notifications
	if fEmail == "no-reply@teams.mail.microsoft" {
		return buildRuleResult(msg, "DEV_NOTIFICATION", 0.98, "Thông báo tin nhắn / mention trên Microsoft Teams", false)
	}
	if fEmail == "azuredevops@microsoft.com" {
		return buildRuleResult(msg, "DEV_NOTIFICATION", 0.98, "Thông báo work item / bug từ Azure DevOps", false)
	}

	// 7. Known OTP / Authentication / Security Transactional
	if securityTransactionalSenders[fEmail] {
		return buildRuleResult(msg, "ACCOUNT_SECURITY", 0.97, "Email xác thực tài khoản / OTP / thông báo bảo mật", false)
	}

	return nil
}

func buildRuleResult(msg EmailMessage, category string, confidence float64, reason string, needsReply bool) *ClassifiedEmail {
	meta := CategoryByCode[category]
	return &ClassifiedEmail{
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
		Source:       "rule",
		Subject:      msg.Subject,
		FromDisplay:  msg.FormatFromDisplay(),
		DateISO:      msg.DateISO,
	}
}

func matchesSenderOrDomain(email string, senders, domains []string) bool {
	if strings.TrimSpace(email) == "" {
		return false
	}
	for _, s := range senders {
		if strings.EqualFold(strings.TrimSpace(s), email) {
			return true
		}
	}
	return isDomainMatch(email, domains)
}

func isDomainMatch(email string, domains []string) bool {
	at := strings.LastIndexByte(email, '@')
	if at < 0 || at+1 >= len(email) {
		return false
	}
	domain := strings.ToLower(email[at+1:])
	for _, d := range domains {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
		if clean == "" {
			continue
		}
		if domain == clean || strings.HasSuffix(domain, "."+clean) {
			return true
		}
	}
	return false
}

func containsAny(haystack string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

func hasMixedCaseAfterFirst(s string) bool {
	hasUpperAfterFirst := false
	hasLower := false
	for i, r := range s {
		if i > 0 && unicode.IsUpper(r) {
			hasUpperAfterFirst = true
		}
		if unicode.IsLower(r) {
			hasLower = true
		}
	}
	return hasUpperAfterFirst && hasLower
}
