package email

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

var (
	StandardImapFolders = []string{"Archive", "Trash", "Sent", "Drafts", "Spam"}

	folderAliases = map[string][]string{
		"Archive": {"Archive", "Archives"},
		"Spam":    {"Spam", "Junk", "Junk Email", "Junk E-mail", "Bulk Mail"},
		"Trash":   {"Trash", "Deleted Items", "Deleted Messages", "Bin"},
		"Sent":    {"Sent", "Sent Items", "Sent Messages"},
		"Drafts":  {"Drafts", "Draft"},
	}

	specialUseByFolder = map[string]imap.MailboxAttr{
		"Archive": imap.MailboxAttrArchive,
		"Spam":    imap.MailboxAttrJunk,
		"Trash":   imap.MailboxAttrTrash,
		"Sent":    imap.MailboxAttrSent,
		"Drafts":  imap.MailboxAttrDrafts,
	}
)

// IMAPClient implements native Go IMAP and SMTP mailbox operations.
type IMAPClient struct {
	account AccountConfig
}

// NewIMAPClient creates a mailbox client backed by AccountConfig resolved from local config files and environment.
func NewIMAPClient(overrideAccount string) *IMAPClient {
	return &IMAPClient{
		account: LoadAccountConfig(overrideAccount),
	}
}

func (c *IMAPClient) AccountID() string {
	return c.account.AccountID
}

func (c *IMAPClient) AccountInfo() AccountConfig {
	return c.account
}

// LoadAccountConfig reads accounts.json / imap.json and applies IMAP_*/SMTP_* environment overrides.
func LoadAccountConfig(overrideAccount string) AccountConfig {
	cfg := AccountConfig{
		ImapPort:        993,
		ImapUseSSL:      true,
		SmtpPort:        587,
		SmtpUseStartTLS: true,
	}

	home := userHomeDir()

	if data, ok := findFirstReadableFile(
		filepath.Join(home, ".config", "mework", "email-accounts.json"),
	); ok {
		var parsed struct {
			ActiveID        string `json:"activeId"`
			ActiveAccountID string `json:"activeAccountId"`
			Accounts        []struct {
				ID         string `json:"id"`
				Email      string `json:"email"`
				SenderName string `json:"senderName"`
				Label      string `json:"label"`
				Provider   string `json:"provider"`
				Imap       *struct {
					ImapHost string `json:"imapHost"`
					ImapPort int    `json:"imapPort"`
					Insecure bool   `json:"insecure"`
					SmtpHost string `json:"smtpHost"`
					SmtpPort int    `json:"smtpPort"`
					Username string `json:"username"`
				} `json:"imap"`
			} `json:"accounts"`
		}
		if json.Unmarshal(data, &parsed) == nil && len(parsed.Accounts) > 0 {
			activeID := firstNonEmpty(parsed.ActiveID, parsed.ActiveAccountID)
			selectedIdx := -1
			for i, a := range parsed.Accounts {
				if overrideAccount != "" && strings.EqualFold(a.ID, overrideAccount) {
					selectedIdx = i
					break
				}
				if activeID != "" && strings.EqualFold(a.ID, activeID) {
					selectedIdx = i
				}
			}
			if selectedIdx < 0 {
				selectedIdx = 0
			}
			a := parsed.Accounts[selectedIdx]
			cfg.AccountID = a.ID
			cfg.Email = a.Email
			cfg.SenderName = a.SenderName
			cfg.Label = a.Label
			cfg.Provider = a.Provider
			if a.Imap != nil {
				cfg.ImapHost = a.Imap.ImapHost
				if a.Imap.ImapPort > 0 {
					cfg.ImapPort = a.Imap.ImapPort
				}
				cfg.ImapUseSSL = !a.Imap.Insecure
				cfg.SmtpHost = a.Imap.SmtpHost
				if a.Imap.SmtpPort > 0 {
					cfg.SmtpPort = a.Imap.SmtpPort
				}
				cfg.Username = a.Imap.Username
			}
		}
	}

	if data, ok := findFirstReadableFile(
		filepath.Join(home, ".config", "mework", "imap.json"),
	); ok {
		var loaded AccountConfig
		if json.Unmarshal(data, &loaded) == nil {
			if strings.TrimSpace(loaded.AccountID) != "" {
				cfg.AccountID = strings.TrimSpace(loaded.AccountID)
			}
			if strings.TrimSpace(loaded.Email) != "" {
				cfg.Email = strings.TrimSpace(loaded.Email)
			}
			if strings.TrimSpace(loaded.SenderName) != "" {
				cfg.SenderName = strings.TrimSpace(loaded.SenderName)
			}
			if strings.TrimSpace(loaded.ImapHost) != "" {
				cfg.ImapHost = strings.TrimSpace(loaded.ImapHost)
			}
			if loaded.ImapPort > 0 {
				cfg.ImapPort = loaded.ImapPort
			}
			cfg.ImapUseSSL = loaded.ImapUseSSL
			if strings.TrimSpace(loaded.SmtpHost) != "" {
				cfg.SmtpHost = strings.TrimSpace(loaded.SmtpHost)
			}
			if loaded.SmtpPort > 0 {
				cfg.SmtpPort = loaded.SmtpPort
			}
			cfg.SmtpUseStartTLS = loaded.SmtpUseStartTLS
			if strings.TrimSpace(loaded.Username) != "" {
				cfg.Username = strings.TrimSpace(loaded.Username)
			}
			if strings.TrimSpace(loaded.Password) != "" {
				cfg.Password = loaded.Password
			}
		}
	}

	if v := strings.TrimSpace(os.Getenv("IMAP_HOST")); v != "" {
		cfg.ImapHost = v
	}
	if v := strings.TrimSpace(os.Getenv("IMAP_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			cfg.ImapPort = p
		}
	}
	if v := strings.TrimSpace(os.Getenv("IMAP_USE_SSL")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.ImapUseSSL = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("IMAP_USERNAME")); v != "" {
		cfg.Username = v
	}
	if v := os.Getenv("IMAP_PASSWORD"); v != "" {
		cfg.Password = v
	}
	if v := strings.TrimSpace(os.Getenv("SMTP_HOST")); v != "" {
		cfg.SmtpHost = v
	}
	if v := strings.TrimSpace(os.Getenv("SMTP_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			cfg.SmtpPort = p
		}
	}
	if v := strings.TrimSpace(os.Getenv("SMTP_USE_STARTTLS")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.SmtpUseStartTLS = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("SMTP_FROM_NAME")); v != "" {
		cfg.SenderName = v
	}
	if v := strings.TrimSpace(os.Getenv("EMAIL_ADDRESS")); v != "" {
		cfg.Email = v
	}

	if strings.TrimSpace(cfg.AccountID) == "" && strings.TrimSpace(cfg.Email) != "" {
		cfg.AccountID = "imap:" + strings.TrimSpace(cfg.Email)
	}
	if strings.TrimSpace(cfg.Username) == "" && strings.TrimSpace(cfg.Email) != "" {
		cfg.Username = strings.TrimSpace(cfg.Email)
	}
	if strings.TrimSpace(cfg.Email) == "" && strings.Contains(cfg.Username, "@") {
		cfg.Email = strings.TrimSpace(cfg.Username)
	}
	if cfg.Provider == "" && cfg.ImapHost != "" {
		cfg.Provider = "imap"
	}
	if cfg.Label == "" {
		cfg.Label = firstNonEmpty(cfg.SenderName, "IMAP")
	}

	return cfg
}

// ParseUID parses `<uidValidity>:<uid>` or `<uid>` into optional UIDValidity and imap.UID.
func ParseUID(id string) (uidValidity *uint32, uid imap.UID, ok bool) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return nil, 0, false
	}
	if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
		left := trimmed[:colon]
		right := trimmed[colon+1:]
		uv, errLeft := strconv.ParseUint(left, 10, 32)
		u, errRight := strconv.ParseUint(right, 10, 32)
		if errLeft == nil && errRight == nil && u > 0 {
			uv32 := uint32(uv)
			return &uv32, imap.UID(u), true
		}
		if errLeft == nil && uv > 0 {
			return nil, imap.UID(uv), true
		}
		return nil, 0, false
	}
	raw, err := strconv.ParseUint(trimmed, 10, 32)
	if err != nil || raw == 0 {
		return nil, 0, false
	}
	return nil, imap.UID(raw), true
}

func (c *IMAPClient) connectIMAP(ctx context.Context) (*imapclient.Client, error) {
	if strings.TrimSpace(c.account.ImapHost) == "" ||
		strings.TrimSpace(c.account.Username) == "" ||
		strings.TrimSpace(c.account.Password) == "" {
		return nil, fmt.Errorf("missing IMAP config (imapHost/username/password) in ~/.config/mework/imap.json or env")
	}

	port := c.account.ImapPort
	if port <= 0 {
		port = 993
	}
	addr := net.JoinHostPort(c.account.ImapHost, strconv.Itoa(port))
	tlsCfg := &tls.Config{ServerName: c.account.ImapHost}
	opts := &imapclient.Options{
		TLSConfig: tlsCfg,
		Dialer:    &net.Dialer{Timeout: 30 * time.Second},
	}

	type connRes struct {
		client *imapclient.Client
		err    error
	}
	ch := make(chan connRes, 1)
	go func() {
		var (
			client *imapclient.Client
			err    error
		)
		if c.account.ImapUseSSL && port == 993 {
			client, err = imapclient.DialTLS(addr, opts)
		} else {
			client, err = imapclient.DialStartTLS(addr, opts)
			if err != nil && !c.account.ImapUseSSL {
				client, err = imapclient.DialInsecure(addr, opts)
			}
		}
		if err != nil {
			ch <- connRes{nil, err}
			return
		}
		if loginErr := client.Login(c.account.Username, c.account.Password).Wait(); loginErr != nil {
			_ = client.Close()
			ch <- connRes{nil, loginErr}
			return
		}
		ch <- connRes{client, nil}
	}()

	select {
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.client != nil {
				_ = r.client.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		return r.client, r.err
	}
}

func (c *IMAPClient) resolveFolder(client *imapclient.Client, logicalName string, createIfMissing bool) (mailboxName string, created bool, err error) {
	if strings.EqualFold(strings.TrimSpace(logicalName), "INBOX") {
		return "INBOX", false, nil
	}

	listOpts := &imap.ListOptions{}
	if client.Caps().Has(imap.CapSpecialUse) {
		listOpts.ReturnSpecialUse = true
	}
	boxes, listErr := client.List("", "*", listOpts).Collect()
	if listErr == nil {
		if attr, ok := specialUseByFolder[logicalName]; ok {
			for _, b := range boxes {
				if slices.Contains(b.Attrs, attr) {
					return b.Mailbox, false, nil
				}
			}
		}

		aliases := folderAliases[logicalName]
		if len(aliases) == 0 {
			aliases = []string{logicalName}
		}
		for _, alias := range aliases {
			for _, b := range boxes {
				if strings.EqualFold(b.Mailbox, alias) {
					return b.Mailbox, false, nil
				}
				if b.Delim != 0 {
					parts := strings.Split(b.Mailbox, string(b.Delim))
					if len(parts) > 0 && strings.EqualFold(parts[len(parts)-1], alias) {
						return b.Mailbox, false, nil
					}
				}
			}
		}
	}

	if !createIfMissing {
		return "", false, nil
	}

	targetName := logicalName
	if err := client.Create(targetName, nil).Wait(); err != nil {
		// Retry with INBOX prefix if server uses single hierarchy rooted at INBOX.
		for _, b := range boxes {
			if strings.EqualFold(b.Mailbox, "INBOX") && b.Delim != 0 {
				prefixed := "INBOX" + string(b.Delim) + logicalName
				if err2 := client.Create(prefixed, nil).Wait(); err2 == nil {
					return prefixed, true, nil
				}
				break
			}
		}
		return "", false, err
	}
	return targetName, true, nil
}

func (c *IMAPClient) EnsureStandardFolders(ctx context.Context) ([]string, error) {
	client, err := c.connectIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	var created []string
	for _, folder := range StandardImapFolders {
		_, wasCreated, rErr := c.resolveFolder(client, folder, true)
		if rErr != nil {
			return created, rErr
		}
		if wasCreated {
			created = append(created, folder)
		}
	}
	_ = client.Logout().Wait()
	return created, nil
}

func (c *IMAPClient) LoadMessages(ctx context.Context, mailbox string, limit, offset int) ([]EmailMessage, error) {
	if strings.TrimSpace(mailbox) == "" {
		mailbox = "INBOX"
	}
	if limit <= 0 {
		limit = 30
	}
	if offset < 0 {
		offset = 0
	}

	client, err := c.connectIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	targetBox, _, err := c.resolveFolder(client, mailbox, false)
	if err != nil || targetBox == "" {
		_ = client.Logout().Wait()
		return nil, err
	}

	selData, err := client.Select(targetBox, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return nil, err
	}
	if selData.NumMessages == 0 {
		_ = client.Logout().Wait()
		return nil, nil
	}

	searchData, err := client.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
	if err != nil {
		return nil, err
	}
	allUIDs := searchData.AllUIDs()
	if len(allUIDs) == 0 {
		_ = client.Logout().Wait()
		return nil, nil
	}

	// Sort newest UIDs first
	slices.SortFunc(allUIDs, func(a, b imap.UID) int {
		if a > b {
			return -1
		}
		if a < b {
			return 1
		}
		return 0
	})
	if offset >= len(allUIDs) {
		_ = client.Logout().Wait()
		return nil, nil
	}
	end := offset + limit
	if end > len(allUIDs) {
		end = len(allUIDs)
	}
	selectedUIDs := allUIDs[offset:end]

	uidSet := imap.UIDSetNum(selectedUIDs...)
	bodySection := &imap.FetchItemBodySection{Peek: true}
	fetchOpts := &imap.FetchOptions{
		UID:          true,
		Flags:        true,
		InternalDate: true,
		Envelope:     true,
		BodySection:  []*imap.FetchItemBodySection{bodySection},
	}

	buffers, err := client.Fetch(uidSet, fetchOpts).Collect()
	if err != nil {
		return nil, err
	}

	byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(buffers))
	for _, buf := range buffers {
		byUID[buf.UID] = buf
	}

	mailboxLabel := strings.ToUpper(mailbox)
	if strings.EqualFold(mailbox, "inbox") {
		mailboxLabel = "INBOX"
	}

	messages := make([]EmailMessage, 0, len(selectedUIDs))
	for _, uid := range selectedUIDs {
		buf := byUID[uid]
		if buf == nil {
			continue
		}

		id := fmt.Sprintf("%d:%d", selData.UIDValidity, uint32(uid))
		rawBytes := buf.FindBodySection(bodySection)
		parsed := ParseMIMEMessage(rawBytes)

		if parsed.Subject == "" && buf.Envelope != nil {
			parsed.Subject = strings.TrimSpace(buf.Envelope.Subject)
		}
		if parsed.FromEmail == "" && buf.Envelope != nil && len(buf.Envelope.From) > 0 {
			parsed.FromName = firstNonEmpty(parsed.FromName, buf.Envelope.From[0].Name)
			parsed.FromEmail = strings.ToLower(strings.TrimSpace(buf.Envelope.From[0].Addr()))
		}
		if len(parsed.ToEmails) == 0 && buf.Envelope != nil {
			for _, to := range buf.Envelope.To {
				if addr := strings.ToLower(strings.TrimSpace(to.Addr())); addr != "" {
					parsed.ToEmails = append(parsed.ToEmails, addr)
				}
			}
		}
		if parsed.MessageID == "" && buf.Envelope != nil && strings.TrimSpace(buf.Envelope.MessageID) != "" {
			parsed.MessageID = "<" + strings.Trim(strings.TrimSpace(buf.Envelope.MessageID), "<>") + ">"
		}
		if parsed.MessageID == "" {
			parsed.MessageID = id
		}

		internalDateMs := int64(0)
		if !buf.InternalDate.IsZero() {
			internalDateMs = buf.InternalDate.UnixMilli()
		} else if buf.Envelope != nil && !buf.Envelope.Date.IsZero() {
			internalDateMs = buf.Envelope.Date.UnixMilli()
		}

		if parsed.DateISO == "" {
			if !buf.InternalDate.IsZero() {
				parsed.DateISO = buf.InternalDate.Format(time.RFC3339)
			} else if buf.Envelope != nil && !buf.Envelope.Date.IsZero() {
				parsed.DateISO = buf.Envelope.Date.Format(time.RFC3339)
			}
		}

		unread := !slices.Contains(buf.Flags, imap.FlagSeen)
		starred := slices.Contains(buf.Flags, imap.FlagFlagged)
		labels := []string{mailboxLabel}
		if unread {
			labels = append(labels, "UNREAD")
		}
		if starred {
			labels = append(labels, "STARRED")
		}

		subjLower := strings.ToLower(parsed.Subject)
		maybeContactForm := strings.Contains(subjLower, "contact form") ||
			strings.Contains(subjLower, "website form") ||
			strings.Contains(subjLower, "new inquiry") ||
			strings.Contains(subjLower, "global site")
		var cf *ContactFormFields
		if maybeContactForm {
			cf = ParseContactForm(parsed.BodyText)
		}

		messages = append(messages, EmailMessage{
			ID:             id,
			MessageID:      parsed.MessageID,
			Subject:        parsed.Subject,
			FromName:       parsed.FromName,
			FromEmail:      parsed.FromEmail,
			ToEmails:       parsed.ToEmails,
			ReturnPath:     parsed.ReturnPath,
			AuthResults:    parsed.AuthResults,
			DateISO:        parsed.DateISO,
			InternalDateMs: internalDateMs,
			Unread:         unread,
			Starred:        starred,
			LabelIDs:       labels,
			Snippet:        BuildSnippet(parsed.BodyText),
			BodyText:       truncateRunes(parsed.BodyText, 1200),
			ContactForm:    cf,
		})
	}

	_ = client.Logout().Wait()
	return messages, nil
}

func (c *IMAPClient) ReadMessage(ctx context.Context, id string) (string, string, error) {
	uv, uid, ok := ParseUID(id)
	if !ok {
		return "", "", fmt.Errorf("invalid email ID: %s", id)
	}

	client, err := c.connectIMAP(ctx)
	if err != nil {
		return "", "", err
	}
	defer client.Close()

	candidates := []string{"INBOX"}
	if archiveBox, _, _ := c.resolveFolder(client, "Archive", false); archiveBox != "" {
		candidates = append(candidates, archiveBox)
	}

	bodySection := &imap.FetchItemBodySection{Peek: true}
	fetchOpts := &imap.FetchOptions{
		UID:         true,
		BodySection: []*imap.FetchItemBodySection{bodySection},
	}

	for _, folder := range candidates {
		selData, sErr := client.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
		if sErr != nil {
			continue
		}
		if uv != nil && *uv != selData.UIDValidity {
			continue
		}
		searchData, err := client.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{imap.UIDSetNum(uid)}}, nil).Wait()
		if err != nil || len(searchData.AllUIDs()) == 0 {
			continue
		}
		buffers, err := client.Fetch(imap.UIDSetNum(uid), fetchOpts).Collect()
		if err != nil || len(buffers) == 0 {
			continue
		}
		parsed := ParseMIMEMessage(buffers[0].FindBodySection(bodySection))
		_ = client.Logout().Wait()
		return BuildSnippet(parsed.BodyText), parsed.BodyText, nil
	}

	return "", "", fmt.Errorf("email ID %s not found on IMAP server", id)
}

func (c *IMAPClient) ApplyLabels(ctx context.Context, idToLabel map[string]string) (map[string]int, error) {
	counts := make(map[string]int)
	if len(idToLabel) == 0 {
		return counts, nil
	}

	client, err := c.connectIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	selData, err := client.Select("INBOX", &imap.SelectOptions{ReadOnly: false}).Wait()
	if err != nil {
		return nil, err
	}

	byLabel := make(map[string][]imap.UID)
	for id, label := range idToLabel {
		label = strings.TrimSpace(label)
		if label == "" {
			continue
		}
		uv, uid, ok := ParseUID(id)
		if ok && (uv == nil || *uv == selData.UIDValidity) {
			byLabel[label] = append(byLabel[label], uid)
		}
	}

	for label, uids := range byLabel {
		if len(uids) == 0 {
			continue
		}
		uidSet := imap.UIDSetNum(uids...)
		staleFlags := make([]imap.Flag, 0, len(AllImapLabels))
		for _, l := range AllImapLabels {
			if !strings.EqualFold(l, label) {
				staleFlags = append(staleFlags, imap.Flag(l))
			}
		}
		if len(staleFlags) > 0 {
			if err := client.Store(uidSet, &imap.StoreFlags{
				Op:     imap.StoreFlagsDel,
				Silent: true,
				Flags:  staleFlags,
			}, nil).Close(); err != nil {
				return counts, err
			}
		}
		if err := client.Store(uidSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.Flag(label)},
		}, nil).Close(); err != nil {
			return counts, err
		}
		counts[label] = len(uids)
	}

	_ = client.Logout().Wait()
	return counts, nil
}

func (c *IMAPClient) ModifyMessages(ctx context.Context, ids []string, addLabels, removeLabels []string) error {
	if len(ids) == 0 {
		return nil
	}

	client, err := c.connectIMAP(ctx)
	if err != nil {
		return err
	}
	defer client.Close()

	selData, err := client.Select("INBOX", &imap.SelectOptions{ReadOnly: false}).Wait()
	if err != nil {
		return err
	}

	var uids []imap.UID
	for _, id := range ids {
		if uv, uid, ok := ParseUID(id); ok && (uv == nil || *uv == selData.UIDValidity) {
			uids = append(uids, uid)
		}
	}
	if len(uids) == 0 {
		_ = client.Logout().Wait()
		return nil
	}

	uidSet := imap.UIDSetNum(uids...)
	if hasLabel(addLabels, "STARRED") {
		if err := client.Store(uidSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsAdd,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagFlagged},
		}, nil).Close(); err != nil {
			return err
		}
	}
	if hasLabel(removeLabels, "STARRED") {
		if err := client.Store(uidSet, &imap.StoreFlags{
			Op:     imap.StoreFlagsDel,
			Silent: true,
			Flags:  []imap.Flag{imap.FlagFlagged},
		}, nil).Close(); err != nil {
			return err
		}
	}

	moveTarget := ""
	switch {
	case hasLabel(addLabels, "Trash"):
		moveTarget = "Trash"
	case hasLabel(addLabels, "Spam"):
		moveTarget = "Spam"
	case hasLabel(addLabels, "Archive"):
		moveTarget = "Archive"
	}

	if moveTarget != "" {
		destBox, _, err := c.resolveFolder(client, moveTarget, true)
		if err != nil {
			return err
		}
		if destBox != "" {
			if err := moveUIDs(client, uidSet, destBox); err != nil {
				return err
			}
		}
	}

	_ = client.Logout().Wait()
	return nil
}

func (c *IMAPClient) MoveMessage(ctx context.Context, id, targetLogicalFolder, imapLabel string) error {
	uv, uid, ok := ParseUID(id)
	if !ok {
		return fmt.Errorf("invalid email ID: %s", id)
	}

	client, err := c.connectIMAP(ctx)
	if err != nil {
		return err
	}
	defer client.Close()

	destBox, _, err := c.resolveFolder(client, targetLogicalFolder, true)
	if err != nil || destBox == "" {
		if err != nil {
			return err
		}
		return fmt.Errorf("unable to resolve or create folder %s", targetLogicalFolder)
	}

	searchFolders := []string{"INBOX"}
	if !strings.EqualFold(targetLogicalFolder, "Archive") {
		if archiveBox, _, _ := c.resolveFolder(client, "Archive", false); archiveBox != "" {
			searchFolders = append(searchFolders, archiveBox)
		}
	}

	uidSet := imap.UIDSetNum(uid)
	for _, folder := range searchFolders {
		selData, sErr := client.Select(folder, &imap.SelectOptions{ReadOnly: false}).Wait()
		if sErr != nil {
			continue
		}
		if uv != nil && *uv != selData.UIDValidity {
			continue
		}
		searchData, err := client.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{uidSet}}, nil).Wait()
		if err != nil || len(searchData.AllUIDs()) == 0 {
			continue
		}

		if strings.TrimSpace(imapLabel) != "" {
			var staleFlags []imap.Flag
			for _, l := range AllImapLabels {
				if !strings.EqualFold(l, imapLabel) {
					staleFlags = append(staleFlags, imap.Flag(l))
				}
			}
			if len(staleFlags) > 0 {
				if err := client.Store(uidSet, &imap.StoreFlags{
					Op:     imap.StoreFlagsDel,
					Silent: true,
					Flags:  staleFlags,
				}, nil).Close(); err != nil {
					return err
				}
			}
			if err := client.Store(uidSet, &imap.StoreFlags{
				Op:     imap.StoreFlagsAdd,
				Silent: true,
				Flags:  []imap.Flag{imap.Flag(strings.TrimSpace(imapLabel))},
			}, nil).Close(); err != nil {
				return err
			}
		}

		if strings.EqualFold(targetLogicalFolder, "Spam") || strings.EqualFold(targetLogicalFolder, "Trash") {
			if err := client.Store(uidSet, &imap.StoreFlags{
				Op:     imap.StoreFlagsDel,
				Silent: true,
				Flags:  []imap.Flag{imap.FlagFlagged},
			}, nil).Close(); err != nil {
				return err
			}
		}

		if err := moveUIDs(client, uidSet, destBox); err != nil {
			return err
		}
		_ = client.Logout().Wait()
		return nil
	}

	return fmt.Errorf("email ID %s not found in INBOX or Archive", id)
}

func moveUIDs(client *imapclient.Client, uidSet imap.UIDSet, destBox string) error {
	if client.Caps().Has(imap.CapMove) {
		if _, err := client.Move(uidSet, destBox).Wait(); err == nil {
			return nil
		}
	}
	if _, err := client.Copy(uidSet, destBox).Wait(); err != nil {
		return err
	}
	if err := client.Store(uidSet, &imap.StoreFlags{
		Op:     imap.StoreFlagsAdd,
		Silent: true,
		Flags:  []imap.Flag{imap.FlagDeleted},
	}, nil).Close(); err != nil {
		return err
	}
	if client.Caps().Has(imap.CapUIDPlus) {
		return client.UIDExpunge(uidSet).Close()
	}
	return client.Expunge().Close()
}

func (c *IMAPClient) SendEmail(ctx context.Context, to, subject, body string) error {
	if strings.TrimSpace(c.account.SmtpHost) == "" ||
		strings.TrimSpace(c.account.Username) == "" ||
		strings.TrimSpace(c.account.Password) == "" ||
		strings.TrimSpace(c.account.Email) == "" {
		return fmt.Errorf("missing SMTP config (smtpHost/username/password/email) in ~/.config/mework/imap.json or env")
	}

	to = strings.TrimSpace(to)
	if to == "" {
		return fmt.Errorf("missing recipient email address (to)")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return fmt.Errorf("empty email body")
	}

	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "Re: Your message"
	}

	port := c.account.SmtpPort
	if port <= 0 {
		port = 587
	}
	addr := net.JoinHostPort(c.account.SmtpHost, strconv.Itoa(port))

	fromHeader := fmt.Sprintf("<%s>", c.account.Email)
	if strings.TrimSpace(c.account.SenderName) != "" {
		fromHeader = fmt.Sprintf("%s <%s>", mime.QEncoding.Encode("utf-8", strings.TrimSpace(c.account.SenderName)), c.account.Email)
	}

	var msg bytes.Buffer
	msg.WriteString("From: " + fromHeader + "\r\n")
	msg.WriteString("To: " + to + "\r\n")
	msg.WriteString("Subject: " + mime.BEncoding.Encode("utf-8", subject) + "\r\n")
	msg.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	msg.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	msg.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	msg.WriteString("\r\n")

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.sendSMTPMessage(addr, to, msg.Bytes())
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}

func (c *IMAPClient) sendSMTPMessage(addr, toAddr string, msgBytes []byte) error {
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	tlsCfg := &tls.Config{ServerName: c.account.SmtpHost}

	var conn net.Conn
	var err error
	useImplicitTLS := c.account.SmtpPort == 465 && !c.account.SmtpUseStartTLS
	if useImplicitTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return err
	}

	client, err := smtp.NewClient(conn, c.account.SmtpHost)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer client.Close()

	if !useImplicitTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return err
			}
		} else if c.account.SmtpUseStartTLS {
			return fmt.Errorf("SMTP server %s does not support STARTTLS", addr)
		}
	}

	var auth smtp.Auth = smtp.PlainAuth("", c.account.Username, c.account.Password, c.account.SmtpHost)
	if ok, mechs := client.Extension("AUTH"); ok {
		upperMechs := strings.ToUpper(mechs)
		if !strings.Contains(upperMechs, "PLAIN") && strings.Contains(upperMechs, "LOGIN") {
			auth = &loginAuth{username: c.account.Username, password: c.account.Password}
		}
	}
	if err := client.Auth(auth); err != nil {
		return err
	}
	if err := client.Mail(c.account.Email); err != nil {
		return err
	}
	if err := client.Rcpt(toAddr); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(msgBytes); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

type loginAuth struct {
	username string
	password string
}

func (a *loginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.Contains(prompt, "username"):
		return []byte(a.username), nil
	case strings.Contains(prompt, "password"):
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("unexpected SMTP LOGIN challenge: %q", string(fromServer))
	}
}

func hasLabel(list []string, target string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), target) {
			return true
		}
	}
	return false
}

func userHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return "."
}

func findFirstReadableFile(paths ...string) ([]byte, bool) {
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			return data, true
		}
	}
	return nil, false
}
