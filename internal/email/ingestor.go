package email

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mework/internal/config"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/telemetry"
)

// Ingestor polls mailboxes via native Go IMAP/SMTP + Classifier engines,
// triggers email_triage jobs for important messages, and executes follow-up actions.
type Ingestor struct {
	cfg           *config.Config
	dispatcher    *engine.Dispatcher
	store         *engine.Store
	telemetry     *telemetry.Client
	clientFactory func(account string) MailboxClient
	cache         *ClassificationCache

	syncMu        sync.Mutex
	seenMu        sync.Mutex
	stateMu       sync.RWMutex
	seenIDs       map[string]time.Time
	startedAt     time.Time
	nextSyncAt    time.Time
	isSyncing     bool
	syncRunsCount int
	lastSync      *SyncResult
	lastSyncAt    time.Time
	lastSyncErr   string
	stopChan      chan struct{}
	wg            sync.WaitGroup
}

func NewIngestor(cfg *config.Config, dispatcher *engine.Dispatcher, store *engine.Store) *Ingestor {
	em := cfg.GetEmailSettings()
	ing := &Ingestor{
		cfg:        cfg,
		dispatcher: dispatcher,
		store:      store,
		telemetry:  telemetry.NewClient(cfg.BlazoEndpoint, cfg.BlazoEnabled),
		clientFactory: func(account string) MailboxClient {
			return NewIMAPClient(account)
		},
		cache:    NewClassificationCache(em.CacheFile),
		seenIDs:  make(map[string]time.Time),
		stopChan: make(chan struct{}),
	}
	ing.loadSeenFile()
	return ing
}

// WithTelemetry sets a shared Blazo telemetry client for hot-reload support.
func (ing *Ingestor) WithTelemetry(client *telemetry.Client) *Ingestor {
	if client != nil {
		ing.telemetry = client
	}
	return ing
}

// WithClient injects a fixed MailboxClient (useful in unit and smoke tests).
func (ing *Ingestor) WithClient(client MailboxClient) *Ingestor {
	if client != nil {
		ing.clientFactory = func(string) MailboxClient { return client }
	}
	return ing
}

// WithClientFactory overrides how MailboxClient instances are constructed per sync/action.
func (ing *Ingestor) WithClientFactory(fn func(account string) MailboxClient) *Ingestor {
	if fn != nil {
		ing.clientFactory = fn
	}
	return ing
}

func (ing *Ingestor) newClient(accountOverride string) MailboxClient {
	acct := strings.TrimSpace(accountOverride)
	if acct == "" {
		acct = ing.cfg.GetEmailSettings().Account
	}
	if ing.clientFactory != nil {
		return ing.clientFactory(acct)
	}
	return NewIMAPClient(acct)
}

// Start launches the background polling loop if EmailEnabled is true.
func (ing *Ingestor) Start() {
	em := ing.cfg.GetEmailSettings()
	ing.stateMu.Lock()
	ing.startedAt = time.Now()
	ing.stateMu.Unlock()
	if !em.Enabled {
		log.Printf("[EmailIngestor] EMAIL_ENABLED=false — background email poller disabled")
		return
	}
	interval := em.PollInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ing.stateMu.Lock()
	ing.nextSyncAt = time.Now().Add(interval)
	ing.stateMu.Unlock()

	ing.wg.Add(1)
	go func() {
		defer ing.wg.Done()
		log.Printf("[EmailIngestor] Started native Go IMAP/Classifier poller (address=%s, interval=%v, provider=%s)",
			ResolveMailAddress(em.Account), interval, firstNonEmpty(em.ClassifierProvider, "auto"))

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ing.stopChan:
				return
			case <-ticker.C:
				cur := ing.cfg.GetEmailSettings()
				curInterval := cur.PollInterval
				if curInterval <= 0 {
					curInterval = interval
				}
				ing.stateMu.Lock()
				ing.nextSyncAt = time.Now().Add(curInterval)
				ing.stateMu.Unlock()
				if !cur.Enabled {
					continue
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				res, err := ing.SyncAndIngest(ctx, cur.ScanLimit)
				cancel()
				if err != nil {
					log.Printf("[EmailIngestor] Periodic sync failed: %v", err)
				} else if len(res.QueuedJobIDs) > 0 {
					log.Printf("[EmailIngestor] Periodic sync classified %d emails, queued %d important email triage jobs: %v",
						res.TotalClassified, len(res.QueuedJobIDs), res.QueuedJobIDs)
				}
			}
		}
	}()
}

func (ing *Ingestor) Stop() {
	select {
	case <-ing.stopChan:
		return
	default:
		close(ing.stopChan)
	}
	ing.wg.Wait()
}

// LastSyncStatus returns the latest sync result and capability state for dashboard inspection.
func (ing *Ingestor) LastSyncStatus() map[string]any {
	ing.seenMu.Lock()
	seenCount := len(ing.seenIDs)
	ing.seenMu.Unlock()

	em := ing.cfg.GetEmailSettings()

	ing.stateMu.RLock()
	isSyncing := ing.isSyncing
	lastSyncErr := ing.lastSyncErr
	syncRunsCount := ing.syncRunsCount
	startedAt := ing.startedAt
	nextSyncAt := ing.nextSyncAt
	lastSyncAt := ing.lastSyncAt
	lastSync := ing.lastSync
	ing.stateMu.RUnlock()

	state := "POLLING_ACTIVE"
	if !em.Enabled {
		state = "PAUSED"
	} else if isSyncing {
		state = "SYNCING"
	} else if lastSyncErr != "" {
		state = "ERROR"
	}

	acctInfo := readEmailAccountsInfo(em.Account, ing.cache)
	if ing.clientFactory != nil {
		if c := ing.newClient(em.Account); c != nil {
			liveInfo := c.AccountInfo()
			if liveInfo.AccountID != "" {
				acctInfo.ActiveID = liveInfo.AccountID
			}
			if liveInfo.Email != "" {
				acctInfo.Email = liveInfo.Email
			}
			if liveInfo.Label != "" {
				acctInfo.Label = liveInfo.Label
			}
			if liveInfo.Provider != "" {
				acctInfo.Provider = liveInfo.Provider
			}
			if liveInfo.ImapHost != "" {
				acctInfo.ImapHost = liveInfo.ImapHost
			}
			acctInfo.ImapConfigured = liveInfo.ImapHost != "" && liveInfo.Username != "" && liveInfo.Password != ""
			acctInfo.SmtpConfigured = liveInfo.SmtpHost != "" && liveInfo.Username != "" && liveInfo.Password != "" && liveInfo.Email != ""
		}
	}

	status := map[string]any{
		"engine":                "native-go",
		"state":                 state,
		"enabled":               em.Enabled,
		"poll_interval":         em.PollInterval.String(),
		"scan_limit":            em.ScanLimit,
		"mailbox":               firstNonEmpty(em.Mailbox, "inbox"),
		"active_account":        acctInfo.ActiveID,
		"account_email":         acctInfo.Email,
		"account_label":         acctInfo.Label,
		"account_provider":      acctInfo.Provider,
		"accounts":              acctInfo.Accounts,
		"imap_host":             acctInfo.ImapHost,
		"imap_configured":       acctInfo.ImapConfigured,
		"smtp_configured":       acctInfo.SmtpConfigured,
		"cached_messages_count": acctInfo.CachedMessagesCount,
		"auto_execute_cleanup":  em.AutoExecuteCleanup,
		"apply_labels":          em.ApplyLabels,
		"fix_folders":           em.FixFolders,
		"no_cache":              em.NoCache,
		"important_categories":  em.ImportantCategories,
		"classifier_provider":   firstNonEmpty(em.ClassifierProvider, "auto"),
		"instructions_file":     em.InstructionsFile,
		"rules_file":            em.RulesFile,
		"jev_configured":        strings.TrimSpace(em.JevAPIKey) != "",
		"openai_configured":     strings.TrimSpace(em.LLMBaseURL) != "" && (strings.TrimSpace(em.LLMAPIKey) != "" || isLocalBaseURL(em.LLMBaseURL)),
		"llm_base_url":          em.LLMBaseURL,
		"llm_model":             em.LLMModel,
		"llm_batch_size":        em.LLMBatchSize,
		"llm_concurrency":       em.LLMConcurrency,
		"seen_emails_count":     seenCount,
		"sync_runs_count":       syncRunsCount,
		"last_sync_error":       lastSyncErr,
	}
	if !startedAt.IsZero() {
		status["started_at"] = startedAt.Format(time.RFC3339)
	}
	if !nextSyncAt.IsZero() && em.Enabled {
		status["next_sync_at"] = nextSyncAt.Format(time.RFC3339)
	}
	if !lastSyncAt.IsZero() {
		status["last_sync_at"] = lastSyncAt.Format(time.RFC3339)
	}
	if lastSync != nil {
		status["last_sync_result"] = lastSync
	}
	return status
}

func isLocalBaseURL(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.Contains(lower, "localhost") || strings.Contains(lower, "127.0.0.1")
}

// SyncAndIngest loads messages natively via IMAP, runs rule/AI classification, executes mailbox cleanup/labels,
// and submits email_triage jobs for newly discovered important emails.
func (ing *Ingestor) SyncAndIngest(ctx context.Context, limit int) (*SyncResult, error) {
	return ing.SyncAndIngestWithOptions(ctx, limit, ing.cfg.GetEmailSettings().NoCache)
}

// SyncAndIngestWithOptions runs classification with optional cache bypass (e.g. deep backfill / re-classify).
func (ing *Ingestor) SyncAndIngestWithOptions(ctx context.Context, limit int, noCache bool) (*SyncResult, error) {
	ing.syncMu.Lock()
	defer ing.syncMu.Unlock()

	em := ing.cfg.GetEmailSettings()

	ing.stateMu.Lock()
	ing.isSyncing = true
	ing.syncRunsCount++
	ing.stateMu.Unlock()
	defer func() {
		ing.stateMu.Lock()
		ing.isSyncing = false
		ing.stateMu.Unlock()
	}()

	if limit <= 0 {
		limit = em.ScanLimit
		if limit <= 0 {
			limit = 30
		}
	}

	start := time.Now()
	mailAddr := ResolveMailAddress(em.Account)
	syncRunID := fmt.Sprintf("mail-sync-%d", start.UnixNano())
	tracker := ing.telemetry.StartRun(ctx, syncRunID, fmt.Sprintf("mail:%s:sync", mailAddr), map[string]any{
		"pipeline":     "mail_sync",
		"engine":       "native-go",
		"address":      mailAddr,
		"limit":        limit,
		"auto_execute": em.AutoExecuteCleanup,
	})
	var syncErr error
	var result *SyncResult
	defer func() {
		ing.stateMu.Lock()
		ing.lastSyncAt = time.Now()
		if syncErr != nil {
			ing.lastSyncErr = syncErr.Error()
		} else {
			ing.lastSyncErr = ""
			ing.lastSync = result
		}
		ing.stateMu.Unlock()
		attrs := map[string]any{}
		if result != nil {
			attrs["total_classified"] = result.TotalClassified
			attrs["queued_jobs"] = len(result.QueuedJobIDs)
		}
		tracker.Finish(ctx, attrs, syncErr)
	}()

	client := ing.newClient(em.Account)
	if client == nil {
		syncErr = fmt.Errorf("email client not initialized")
		return nil, syncErr
	}

	if em.FixFolders {
		if _, fErr := client.EnsureStandardFolders(ctx); fErr != nil {
			log.Printf("[EmailIngestor] warn: ensure standard folders failed: %v", fErr)
		}
	}

	mailbox := firstNonEmpty(em.Mailbox, "inbox")
	loadStart := time.Now()
	messages, loadErr := client.LoadMessages(ctx, mailbox, limit, 0)
	loadEnd := time.Now()
	tracker.RecordSpan(ctx, "tool.mail_load", telemetry.SpanTypeTool, loadStart, loadEnd, map[string]any{
		"tool.name":      "mail_load",
		"mailbox":        mailbox,
		"messages_count": len(messages),
	}, loadErr)
	if loadErr != nil {
		syncErr = fmt.Errorf("load IMAP messages: %w", loadErr)
		return nil, syncErr
	}

	clsOpts := ClassifierOptions{
		Provider:         em.ClassifierProvider,
		FallbackToOpenAI: em.FallbackToOpenAI,
		InstructionsFile: em.InstructionsFile,
		RulesFile:        em.RulesFile,
		ApplyLabels:      em.ApplyLabels,
		MinConfidence:    em.MinConfidence,
		Jev: JevConfig{
			BaseURL:        em.JevBaseURL,
			APIKey:         em.JevAPIKey,
			Model:          em.JevModel,
			MaxConcurrency: em.JevConcurrency,
			Timeout:        em.JevTimeout,
		},
		OpenAI: OpenAIConfig{
			BaseURL:        em.LLMBaseURL,
			APIKey:         em.LLMAPIKey,
			Model:          em.LLMModel,
			BatchSize:      em.LLMBatchSize,
			MaxConcurrency: em.LLMConcurrency,
			Timeout:        120 * time.Second,
		},
	}

	clsStart := time.Now()
	items, stats, providerUsed, clsErr := ClassifyMailbox(ctx, messages, clsOpts, ing.cache, !noCache)
	clsEnd := time.Now()
	tracker.RecordSpan(ctx, "tool.mail_classify", telemetry.SpanTypeTool, clsStart, clsEnd, map[string]any{
		"tool.name":        "mail_classify",
		"provider":         providerUsed,
		"total_classified": len(items),
		"from_cache":       stats.FromCache,
		"from_rules":       stats.FromRules,
		"from_jev":         stats.FromJev,
		"from_llm":         stats.FromLLM,
	}, clsErr)
	if clsErr != nil {
		syncErr = fmt.Errorf("classify mailbox: %w", clsErr)
		return nil, syncErr
	}

	if em.AutoExecuteCleanup && len(items) > 0 {
		execStart := time.Now()
		summary, execErr := ExecuteActions(ctx, client, items, em.MinConfidence, em.ApplyLabels)
		tracker.RecordSpan(ctx, "tool.mail_execute", telemetry.SpanTypeTool, execStart, time.Now(), map[string]any{
			"tool.name": "mail_execute",
			"starred":   summary.Starred,
			"moved":     summary.Moved,
		}, execErr)
		if execErr != nil {
			log.Printf("[EmailIngestor] warn: execute mailbox cleanup actions failed: %v", execErr)
		}
	}

	res := &SyncResult{
		TotalClassified: len(items),
		CategoryCounts:  make(map[string]int),
		QueuedJobIDs:    []string{},
	}

	for _, item := range items {
		res.CategoryCounts[item.Category]++
		if !ing.isImportantCategory(item.Category) {
			continue
		}

		dedupKey := firstNonEmpty(item.MessageID, item.ID)
		if ing.isSeen(dedupKey) || ing.isSeen(item.ID) {
			res.SkippedSeen++
			continue
		}

		idempotencyKey := fmt.Sprintf("email_triage:email:%s", item.ID)
		acquireState, _ := ing.store.TryAcquire(idempotencyKey)
		if acquireState != engine.Acquired {
			res.SkippedSeen++
			continue
		}

		jobID := fmt.Sprintf("email_triage-%d", time.Now().UnixNano())
		replyTo := ExtractReplyToEmail(item.FromDisplay)

		payload := map[string]any{
			"source":           "email_ingestor",
			"email_id":         item.ID,
			"email_message_id": item.MessageID,
			"category":         item.Category,
			"priority":         item.Priority,
			"confidence":       item.Confidence,
			"reason":           item.Reason,
			"subject":          item.Subject,
			"from_display":     item.FromDisplay,
			"reply_to":         replyTo,
			"date_iso":         item.DateISO,
		}

		corrID := fmt.Sprintf("corr:email:%s", item.ID)
		payload["correlation_id"] = corrID
		payload["job_id"] = jobID
		payload["flow_type"] = "email_triage"
		payload["context_state"] = "RUNNING_PROCESS"

		job := engine.Job{
			ID:             jobID,
			IdempotencyKey: idempotencyKey,
			PipelineName:   "email_triage",
			Payload:        payload,
			CreatedAt:      time.Now(),
		}

		if err := ing.dispatcher.Submit(job); err != nil {
			ing.store.MarkFailed(idempotencyKey, err.Error())
			log.Printf("[EmailIngestor] Submit email_triage job failed for %s: %v", item.ID, err)
			continue
		}

		eventbus.Default().Publish(
			"email_smtp.onEmailReceived",
			corrID,
			"email_smtp",
			"rule_mail_1_on_received",
			"email_smtp.classifyOnly",
			fmt.Sprintf("Email [%s] %q từ %s ➔ Phân loại qua API (chưa chạy Agent tạo Draft)", item.Category, item.Subject, item.FromDisplay),
			payload,
		)

		ing.markSeen(dedupKey, item.ID)
		res.QueuedJobIDs = append(res.QueuedJobIDs, jobID)
		log.Printf("[EmailIngestor] Queued email_triage job %s for [%s] %q from %s",
			jobID, item.Category, item.Subject, item.FromDisplay)
	}

	res.DurationMs = time.Since(start).Milliseconds()
	result = res
	return res, nil
}

// ReadBody fetches the plain text body of emailID using the configured MailboxClient.
func (ing *Ingestor) ReadBody(ctx context.Context, emailID string) (string, error) {
	client := ing.newClient("")
	return ReadMessageBodyWithClient(ctx, client, emailID)
}

// SendReply sends an email reply via SMTP using the configured MailboxClient.
func (ing *Ingestor) SendReply(ctx context.Context, toEmail, subject, body string) (string, error) {
	client := ing.newClient("")
	return SendReplyWithClient(ctx, client, toEmail, subject, body)
}

// Archive moves emailID to Archive with label AI_Irrelevant using the configured MailboxClient.
func (ing *Ingestor) Archive(ctx context.Context, emailID string) (string, error) {
	client := ing.newClient("")
	return ArchiveWithClient(ctx, client, emailID)
}

// MarkSpam moves emailID to Spam, updates the local ClassificationCache, and adds senderEmail to email-rules.json.
func (ing *Ingestor) MarkSpam(ctx context.Context, emailID, senderEmail string) (string, error) {
	em := ing.cfg.GetEmailSettings()
	client := ing.newClient(em.Account)
	return MarkSpamWithClient(ctx, client, ing.cache, em.RulesFile, emailID, senderEmail)
}

// ReadMessageBodyWithClient fetches plain body text via any MailboxClient.
func ReadMessageBodyWithClient(ctx context.Context, client MailboxClient, emailID string) (string, error) {
	if client == nil {
		return "", fmt.Errorf("missing mailbox client")
	}
	emailID = strings.TrimSpace(emailID)
	if emailID == "" {
		return "", fmt.Errorf("missing email_id to read")
	}
	callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	snippet, body, err := client.ReadMessage(callCtx, emailID)
	if err != nil {
		return "", fmt.Errorf("imap read %s failed: %w", emailID, err)
	}
	if strings.TrimSpace(body) != "" {
		return strings.TrimSpace(body), nil
	}
	return strings.TrimSpace(snippet), nil
}

// SendReplyWithClient normalizes reply subject and dispatches via client.SendEmail.
func SendReplyWithClient(ctx context.Context, client MailboxClient, toEmail, subject, body string) (string, error) {
	if client == nil {
		return "", fmt.Errorf("missing mailbox client")
	}
	toEmail = strings.TrimSpace(toEmail)
	if toEmail == "" {
		return "", fmt.Errorf("missing recipient email address (to)")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return "", fmt.Errorf("empty draft reply body")
	}
	replySubject := strings.TrimSpace(subject)
	if replySubject == "" {
		replySubject = "Re: Your message"
	} else if !strings.HasPrefix(strings.ToLower(replySubject), "re:") {
		replySubject = "Re: " + replySubject
	}

	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := client.SendEmail(callCtx, toEmail, replySubject, body); err != nil {
		return "", fmt.Errorf("smtp send failed: %w", err)
	}
	outBytes, _ := json.Marshal(map[string]any{
		"ok":      true,
		"to":      toEmail,
		"subject": replySubject,
	})
	return string(outBytes), nil
}

// ArchiveWithClient moves emailID into the Archive folder via client.MoveMessage.
func ArchiveWithClient(ctx context.Context, client MailboxClient, emailID string) (string, error) {
	if client == nil {
		return "", fmt.Errorf("missing mailbox client")
	}
	emailID = strings.TrimSpace(emailID)
	if emailID == "" {
		return "", fmt.Errorf("missing email_id to archive")
	}

	callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	if err := client.MoveMessage(callCtx, emailID, "Archive", "AI_Irrelevant"); err != nil {
		return "", fmt.Errorf("imap archive failed: %w", err)
	}
	outBytes, _ := json.Marshal(map[string]any{
		"ok":       true,
		"archived": emailID,
	})
	return string(outBytes), nil
}

// MarkSpamWithClient moves emailID into Spam, updates cache, and records senderEmail in rulesFile.
func MarkSpamWithClient(
	ctx context.Context,
	client MailboxClient,
	cache *ClassificationCache,
	rulesFile string,
	emailID string,
	senderEmail string,
) (string, error) {
	if client == nil {
		return "", fmt.Errorf("missing mailbox client")
	}
	emailID = strings.TrimSpace(emailID)
	if emailID == "" {
		return "", fmt.Errorf("missing email_id to mark spam")
	}

	callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	if err := client.MoveMessage(callCtx, emailID, "Spam", "AI_Spam"); err != nil {
		return "", fmt.Errorf("imap mark spam failed: %w", err)
	}
	if cache != nil {
		cache.UpdateCategoryByID(emailID, "SPAM_BOT", "Người dùng đánh dấu Spam thủ công")
		_ = cache.Save()
	}
	senderBlocked := false
	if s := strings.TrimSpace(senderEmail); s != "" {
		senderBlocked = AppendBlockedSender(rulesFile, s)
	}

	outBytes, _ := json.Marshal(map[string]any{
		"ok":             true,
		"spammed":        emailID,
		"imap_label":     "AI_Spam",
		"sender_blocked": senderBlocked,
	})
	return string(outBytes), nil
}

func (ing *Ingestor) isImportantCategory(cat string) bool {
	cats := ing.cfg.GetEmailSettings().ImportantCategories
	if len(cats) == 0 {
		return ProtectedCategories[strings.ToUpper(strings.TrimSpace(cat))]
	}
	for _, allowed := range cats {
		if strings.EqualFold(allowed, cat) {
			return true
		}
	}
	return false
}

func (ing *Ingestor) isSeen(key string) bool {
	if key == "" {
		return false
	}
	ing.seenMu.Lock()
	defer ing.seenMu.Unlock()
	_, ok := ing.seenIDs[key]
	return ok
}

func (ing *Ingestor) markSeen(keys ...string) {
	ing.seenMu.Lock()
	now := time.Now()
	for _, k := range keys {
		if k != "" {
			ing.seenIDs[k] = now
		}
	}
	ing.saveSeenFileLocked()
	ing.seenMu.Unlock()
}

// UnmarkSeen removes an email from the seen set so it can be re-triaged if needed.
func (ing *Ingestor) UnmarkSeen(keys ...string) {
	ing.seenMu.Lock()
	for _, k := range keys {
		delete(ing.seenIDs, k)
	}
	ing.saveSeenFileLocked()
	ing.seenMu.Unlock()
}

func (ing *Ingestor) loadSeenFile() {
	seenFile := ing.cfg.GetEmailSettings().SeenFile
	if seenFile == "" {
		return
	}
	data, err := os.ReadFile(seenFile)
	if err != nil {
		return
	}
	var m map[string]time.Time
	if err := json.Unmarshal(data, &m); err == nil && m != nil {
		ing.seenMu.Lock()
		ing.seenIDs = m
		ing.seenMu.Unlock()
	}
}

func (ing *Ingestor) saveSeenFileLocked() {
	seenFile := ing.cfg.GetEmailSettings().SeenFile
	if seenFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(seenFile), 0755)
	data, err := json.MarshalIndent(ing.seenIDs, "", "  ")
	if err == nil {
		_ = os.WriteFile(seenFile, data, 0644)
	}
}

// ResolveMailAddress extracts the email address from an account identifier (e.g. "imap:user@host" -> "user@host")
// or falls back to the configured local IMAP/email account config.
func ResolveMailAddress(account string) string {
	trimmed := strings.TrimSpace(account)
	for _, prefix := range []string{"imap:", "smtp:"} {
		if strings.HasPrefix(strings.ToLower(trimmed), prefix) {
			trimmed = strings.TrimSpace(trimmed[len(prefix):])
			break
		}
	}
	if strings.Contains(trimmed, "@") {
		return trimmed
	}
	if cfg := LoadAccountConfig(account); strings.TrimSpace(cfg.Email) != "" {
		return strings.TrimSpace(cfg.Email)
	}
	if trimmed != "" {
		return trimmed
	}
	return "default"
}

type emailAccountsSummary struct {
	ActiveID            string           `json:"active_id"`
	Email               string           `json:"email"`
	Label               string           `json:"label"`
	Provider            string           `json:"provider"`
	ImapHost            string           `json:"imap_host"`
	ImapConfigured      bool             `json:"imap_configured"`
	SmtpConfigured      bool             `json:"smtp_configured"`
	Accounts            []map[string]any `json:"accounts"`
	CachedMessagesCount int              `json:"cached_messages_count"`
}

func readEmailAccountsInfo(overrideAcct string, cache *ClassificationCache) emailAccountsSummary {
	home := userHomeDir()
	acct := LoadAccountConfig(overrideAcct)
	res := emailAccountsSummary{
		ActiveID:       firstNonEmpty(acct.AccountID, overrideAcct),
		Email:          acct.Email,
		Label:          acct.Label,
		Provider:       acct.Provider,
		ImapHost:       acct.ImapHost,
		ImapConfigured: acct.ImapHost != "" && acct.Username != "" && acct.Password != "",
		SmtpConfigured: acct.SmtpHost != "" && acct.Username != "" && acct.Password != "" && acct.Email != "",
		Accounts:       []map[string]any{},
	}

	if data, ok := findFirstReadableFile(
		filepath.Join(home, ".config", "mework", "email-accounts.json"),
	); ok {
		var parsed struct {
			Accounts []struct {
				ID       string `json:"id"`
				Email    string `json:"email"`
				Label    string `json:"label"`
				Provider string `json:"provider"`
			} `json:"accounts"`
		}
		if json.Unmarshal(data, &parsed) == nil {
			for _, a := range parsed.Accounts {
				res.Accounts = append(res.Accounts, map[string]any{
					"id":       a.ID,
					"email":    a.Email,
					"label":    a.Label,
					"provider": a.Provider,
				})
			}
		}
	}

	if len(res.Accounts) == 0 && (res.ActiveID != "" || res.Email != "") {
		res.Accounts = append(res.Accounts, map[string]any{
			"id":       res.ActiveID,
			"email":    res.Email,
			"label":    res.Label,
			"provider": res.Provider,
			"host":     res.ImapHost,
		})
	}

	if cache != nil {
		res.CachedMessagesCount = cache.Count()
	}
	return res
}
