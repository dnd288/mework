package email

import (
	"bytes"
	"html"
	"io"
	"regexp"
	"strings"
	"time"

	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
)

var (
	reScriptTag      = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`)
	reStyleTag       = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`)
	reBlockBreak     = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>|</tr>`)
	reHTMLTag        = regexp.MustCompile(`<[^>]+>`)
	reHorizSpace     = regexp.MustCompile(`[ \t]+`)
	reMultiSpace     = regexp.MustCompile(`\s+`)
	reAngleEmail     = regexp.MustCompile(`<([^<>\s]+@[^<>\s]+)>`)
	reCfSender       = regexp.MustCompile(`(?im)^From:\s*(.+)$`)
	reCfEmail        = regexp.MustCompile(`(?im)^Email:\s*(.+)$`)
	reCfPhone        = regexp.MustCompile(`(?im)^Phone:\s*(.+)$`)
)

// ExtractReplyToEmail extracts the email address inside `<...>` from FromDisplay
// (works for both `"Name <user@domain>"` and `"Form: Name <customer@domain>"`).
func ExtractReplyToEmail(fromDisplay string) string {
	trimmed := strings.TrimSpace(fromDisplay)
	if m := reAngleEmail.FindStringSubmatch(trimmed); len(m) == 2 {
		return strings.TrimSpace(m[1])
	}
	if strings.Contains(trimmed, "@") && !strings.Contains(trimmed, " ") {
		return trimmed
	}
	return ""
}

// StripHTML converts an HTML email body into clean plain text lines.
func StripHTML(rawHTML string) string {
	if strings.TrimSpace(rawHTML) == "" {
		return ""
	}
	text := reScriptTag.ReplaceAllString(rawHTML, " ")
	text = reStyleTag.ReplaceAllString(text, " ")
	text = reBlockBreak.ReplaceAllString(text, "\n")
	text = reHTMLTag.ReplaceAllString(text, " ")
	text = html.UnescapeString(text)

	rawLines := strings.FieldsFunc(text, func(r rune) bool {
		return r == '\r' || r == '\n'
	})
	var lines []string
	for _, line := range rawLines {
		cleaned := strings.TrimSpace(reHorizSpace.ReplaceAllString(line, " "))
		if cleaned != "" {
			lines = append(lines, cleaned)
		}
	}
	return strings.Join(lines, "\n")
}

// BuildSnippet normalizes whitespace and clips bodyText to at most 300 runes.
func BuildSnippet(bodyText string) string {
	if strings.TrimSpace(bodyText) == "" {
		return ""
	}
	normalized := strings.TrimSpace(reMultiSpace.ReplaceAllString(bodyText, " "))
	return truncateRunes(normalized, 300)
}

// ParseContactForm extracts sender/email/phone/message from website contact form bodies.
func ParseContactForm(body string) *ContactFormFields {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	lower := strings.ToLower(body)

	// Format 1: Classic WordPress Contact Form ("New Contact Form Submission" / "Message Body:")
	if strings.Contains(lower, "new contact form submission") || strings.Contains(lower, "message body:") {
		var senderName, emailAddr, phone, message string
		if m := reCfSender.FindStringSubmatch(body); len(m) == 2 {
			senderName = strings.TrimSpace(m[1])
		}
		if m := reCfEmail.FindStringSubmatch(body); len(m) == 2 {
			emailAddr = strings.TrimSpace(m[1])
		}
		if m := reCfPhone.FindStringSubmatch(body); len(m) == 2 {
			phone = strings.TrimSpace(m[1])
		}
		if idx := strings.Index(lower, "message body:"); idx >= 0 {
			msgPart := body[idx+len("message body:"):]
			if footerIdx := strings.Index(msgPart, "\n--"); footerIdx >= 0 {
				msgPart = msgPart[:footerIdx]
			}
			message = truncateRunes(strings.TrimSpace(msgPart), 500)
		}
		if senderName != "" || emailAddr != "" || message != "" {
			return &ContactFormFields{
				SenderName: senderName,
				Email:      emailAddr,
				Phone:      phone,
				Message:    message,
			}
		}
	}

	// Format 2: New site contact form ("New email:\nSource:\n...\nFrom:\n<email>\nMessage:\n<msg>")
	if strings.Contains(lower, "new email:") && strings.Contains(lower, "message:") {
		source := extractMultilineSection(body, "Source:", []string{"From:", "Email:", "Message:"})
		fromVal := extractMultilineSection(body, "From:", []string{"Message:", "Phone:"})
		emailVal := extractMultilineSection(body, "Email:", []string{"Message:", "Phone:"})
		phoneVal := extractMultilineSection(body, "Phone:", []string{"Message:"})
		msgVal := extractMultilineSection(body, "Message:", []string{"\n--"})

		emailAddr := emailVal
		senderName := fromVal
		if strings.TrimSpace(emailAddr) == "" && strings.Contains(fromVal, "@") {
			emailAddr = strings.TrimSpace(fromVal)
			if strings.TrimSpace(source) == "" || strings.EqualFold(strings.TrimSpace(source), "undefined") {
				senderName = strings.TrimSpace(fromVal)
			} else {
				senderName = strings.TrimSpace(fromVal) + " (" + strings.TrimSpace(source) + ")"
			}
		}
		msgVal = truncateRunes(msgVal, 500)
		if senderName != "" || emailAddr != "" || msgVal != "" {
			return &ContactFormFields{
				SenderName: senderName,
				Email:      emailAddr,
				Phone:      phoneVal,
				Message:    msgVal,
			}
		}
	}

	return nil
}

func extractMultilineSection(body, header string, stopMarkers []string) string {
	startRe := regexp.MustCompile(`(?im)^` + regexp.QuoteMeta(header))
	loc := startRe.FindStringIndex(body)
	if loc == nil {
		return ""
	}
	start := loc[1]
	end := len(body)
	rest := body[start:]
	for _, stop := range stopMarkers {
		cleanStop := strings.TrimLeft(stop, "\r\n")
		stopRe := regexp.MustCompile(`(?im)^` + regexp.QuoteMeta(cleanStop))
		if stopLoc := stopRe.FindStringIndex(rest); stopLoc != nil {
			if start+stopLoc[0] < end {
				end = start + stopLoc[0]
			}
		}
	}
	return strings.TrimSpace(body[start:end])
}

// ParsedMIME holds headers and plain body extracted from a raw RFC 5322 message.
type ParsedMIME struct {
	Subject     string
	FromName    string
	FromEmail   string
	ToEmails    []string
	ReturnPath  string
	AuthResults string
	DateISO     string
	MessageID   string
	BodyText    string
}

// ParseMIMEMessage decodes a raw RFC 5322 email into headers, addresses, and plain text body.
func ParseMIMEMessage(raw []byte) ParsedMIME {
	var out ParsedMIME
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		out.BodyText = strings.TrimSpace(string(raw))
		return out
	}
	defer mr.Close()

	if subj, err := mr.Header.Subject(); err == nil {
		out.Subject = strings.TrimSpace(subj)
	}
	if fromAddrs, err := mr.Header.AddressList("From"); err == nil && len(fromAddrs) > 0 {
		out.FromName = strings.TrimSpace(fromAddrs[0].Name)
		out.FromEmail = strings.ToLower(strings.TrimSpace(fromAddrs[0].Address))
	}
	if toAddrs, err := mr.Header.AddressList("To"); err == nil {
		for _, a := range toAddrs {
			if addr := strings.ToLower(strings.TrimSpace(a.Address)); addr != "" {
				out.ToEmails = append(out.ToEmails, addr)
			}
		}
	}
	out.ReturnPath = strings.TrimSpace(mr.Header.Get("Return-Path"))
	out.AuthResults = truncateRunes(strings.TrimSpace(mr.Header.Get("Authentication-Results")), 240)
	if msgID, err := mr.Header.MessageID(); err == nil && strings.TrimSpace(msgID) != "" {
		trimmed := strings.TrimSpace(msgID)
		if !strings.HasPrefix(trimmed, "<") {
			trimmed = "<" + trimmed + ">"
		}
		out.MessageID = trimmed
	} else if rawID := strings.TrimSpace(mr.Header.Get("Message-ID")); rawID != "" {
		out.MessageID = rawID
	}
	if rawDate := strings.TrimSpace(mr.Header.Get("Date")); rawDate != "" {
		out.DateISO = rawDate
	} else if dt, err := mr.Header.Date(); err == nil && !dt.IsZero() {
		out.DateISO = dt.Format(time.RFC3339)
	}

	var plainParts []string
	var htmlParts []string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		switch h := part.Header.(type) {
		case *mail.InlineHeader:
			ct, _, _ := h.ContentType()
			data, readErr := io.ReadAll(io.LimitReader(part.Body, 2<<20))
			if readErr != nil || len(data) == 0 {
				continue
			}
			if strings.Contains(strings.ToLower(ct), "html") {
				htmlParts = append(htmlParts, string(data))
			} else {
				plainParts = append(plainParts, string(data))
			}
		}
	}

	if len(plainParts) > 0 {
		out.BodyText = strings.TrimSpace(strings.Join(plainParts, "\n"))
	} else if len(htmlParts) > 0 {
		out.BodyText = StripHTML(strings.Join(htmlParts, "\n"))
	}
	return out
}
