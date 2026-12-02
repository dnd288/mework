package email

import "mework/internal/approval"

// Plugin-owned approval statuses for the optional Email IMAP/SMTP plugin.
// These live outside internal/approval so deployments without Email carry no email statuses.
const (
	StatusArchived    approval.Status = "ARCHIVED"
	StatusSpam        approval.Status = "SPAM"
	StatusArchiving   approval.Status = "ARCHIVING"
	StatusMarkingSpam approval.Status = "MARKING_SPAM"
)
