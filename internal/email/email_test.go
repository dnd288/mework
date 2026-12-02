package email_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/engine"
)

type dummyPipeline struct {
	name string
}

func (d *dummyPipeline) Name() string { return d.name }
func (d *dummyPipeline) Execute(_ context.Context, _ map[string]any) (string, error) {
	return "===SUMMARY===\n- Tóm tắt test\n===DRAFT_REPLY===\nDear partner,\nThank you.", nil
}

type mockMailboxClient struct {
	mu             sync.Mutex
	account        email.AccountConfig
	messages       []email.EmailMessage
	createdFolders []string
	appliedLabels  map[string]string
	starredIDs     []string
	movedIDs       map[string][]string
	singleMoves    []struct {
		ID     string
		Folder string
		Label  string
	}
	sentEmails []struct {
		To      string
		Subject string
		Body    string
	}
}

func newMockMailboxClient(msgs ...email.EmailMessage) *mockMailboxClient {
	return &mockMailboxClient{
		account: email.AccountConfig{
			AccountID:  "imap:owner@acme.example",
			Email:      "owner@acme.example",
			SenderName: "Alex Dev",
			ImapHost:   "mail.acme.example",
			ImapPort:   993,
			ImapUseSSL: true,
			SmtpHost:   "mail.acme.example",
			SmtpPort:   587,
			Username:   "owner@acme.example",
			Password:   "secret",
		},
		messages:      msgs,
		appliedLabels: make(map[string]string),
		movedIDs:      make(map[string][]string),
	}
}

func (m *mockMailboxClient) AccountID() string          { return m.account.AccountID }
func (m *mockMailboxClient) AccountInfo() email.AccountConfig { return m.account }
func (m *mockMailboxClient) EnsureStandardFolders(_ context.Context) ([]string, error) {
	return m.createdFolders, nil
}
func (m *mockMailboxClient) LoadMessages(_ context.Context, _ string, limit, offset int) ([]email.EmailMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if offset >= len(m.messages) {
		return nil, nil
	}
	end := len(m.messages)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	out := make([]email.EmailMessage, end-offset)
	copy(out, m.messages[offset:end])
	return out, nil
}
func (m *mockMailboxClient) ReadMessage(_ context.Context, id string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, msg := range m.messages {
		if msg.ID == id {
			return msg.Snippet, msg.BodyText, nil
		}
	}
	return "", "", io.EOF
}
func (m *mockMailboxClient) ApplyLabels(_ context.Context, idToLabel map[string]string) (map[string]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	counts := make(map[string]int)
	for id, lbl := range idToLabel {
		m.appliedLabels[id] = lbl
		counts[lbl]++
	}
	return counts, nil
}
func (m *mockMailboxClient) ModifyMessages(_ context.Context, ids []string, addLabels, _ []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, lbl := range addLabels {
		if strings.EqualFold(lbl, "STARRED") {
			m.starredIDs = append(m.starredIDs, ids...)
		} else {
			m.movedIDs[lbl] = append(m.movedIDs[lbl], ids...)
		}
	}
	return nil
}
func (m *mockMailboxClient) MoveMessage(_ context.Context, id, targetLogicalFolder, imapLabel string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.singleMoves = append(m.singleMoves, struct {
		ID     string
		Folder string
		Label  string
	}{ID: id, Folder: targetLogicalFolder, Label: imapLabel})
	return nil
}
func (m *mockMailboxClient) SendEmail(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sentEmails = append(m.sentEmails, struct {
		To      string
		Subject string
		Body    string
	}{To: to, Subject: subject, Body: body})
	return nil
}

func makeTestMsg(id, subject, fromName, fromEmail string, toEmails []string, body string, cf *email.ContactFormFields, returnPath string) email.EmailMessage {
	return email.EmailMessage{
		ID:          id,
		MessageID:   "<" + id + "@test.local>",
		Subject:     subject,
		FromName:    fromName,
		FromEmail:   fromEmail,
		ToEmails:    toEmails,
		ReturnPath:  returnPath,
		DateISO:     "2026-11-27T01:00:00Z",
		Unread:      true,
		LabelIDs:    []string{"INBOX"},
		Snippet:     email.BuildSnippet(body),
		BodyText:    body,
		ContactForm: cf,
	}
}

func TestExtractReplyToEmail(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Alice Tran <alice@partner.example>", "alice@partner.example"},
		{"Form: Bob Lee <bob@client.example>", "bob@client.example"},
		{"<stakeholder@client-org.example>", "stakeholder@client-org.example"},
		{"plain@example.com", "plain@example.com"},
	}
	for _, tc := range cases {
		if got := email.ExtractReplyToEmail(tc.in); got != tc.want {
			t.Fatalf("ExtractReplyToEmail(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMIMEContactFormAndDeterministicRules(t *testing.T) {
	rules := email.DynamicEmailRules{
		IrrelevantDomains:   []string{"tax.gov.example"},
		IrrelevantSenders:   []string{"test@example.com"},
		EventDomains:        []string{"events-assoc.example.org"},
		InternalDomains:     []string{"acme.example"},
		ProtectedSenders:    []string{"owner@acme.example", "noreply-form@acme.example"},
		ContactFormSenders:  []string{"noreply-form@acme.example"},
		ContactFormSubjects: []string{"acme global site"},
	}

	// 1. Classic WordPress Contact Form spam bot
	enBotBody := "From: Spam Sender\nSubject: New Contact Form Submission\n\nEmail: spambot@example.com\n\nMessage Body:\nI would like more information. Please contact me by email — vietnam software outsourcing.\n\n--\nThis is a notification."
	cf1 := email.ParseContactForm(enBotBody)
	if cf1 == nil || cf1.Email != "spambot@example.com" {
		t.Fatalf("ParseContactForm classic failed: %+v", cf1)
	}
	res1 := email.ClassifyDeterministic(makeTestMsg("1", "acme global site", "ACME Site", "noreply-form@acme.example", []string{"info@acme.example"}, enBotBody, cf1, ""), rules)
	if res1 == nil || res1.Category != "SPAM_BOT" || res1.ImapLabel != "AI_Spam" {
		t.Fatalf("expected SPAM_BOT/AI_Spam for English bot, got: %+v", res1)
	}

	// 2. New site contact form test@example.com
	newFormBody := "New email:\nSource:\nundefined\nFrom:\ntest@example.com\nMessage:\nhello baseline\n"
	cf2 := email.ParseContactForm(newFormBody)
	if cf2 == nil || cf2.Email != "test@example.com" || cf2.Message != "hello baseline" {
		t.Fatalf("ParseContactForm new format failed: %+v", cf2)
	}
	res2 := email.ClassifyDeterministic(makeTestMsg("2", "new email from acme global site!", "acme global site", "noreply-form@acme.example", []string{"info@acme.example"}, newFormBody, cf2, ""), rules)
	if res2 == nil || res2.Category != "IRRELEVANT_ADMIN" || res2.ImapLabel != "AI_Irrelevant" {
		t.Fatalf("expected IRRELEVANT_ADMIN for test form, got: %+v", res2)
	}

	// 3. Event FYI
	res3 := email.ClassifyDeterministic(makeTestMsg("3", "Thư mời tham dự Hội nghị", "Tech Summit", "contact@events-assoc.example.org", []string{"info@acme.example"}, "Kính mời...", nil, ""), rules)
	if res3 == nil || res3.Category != "EVENT_NOTICE" || res3.NeedsReply == nil || *res3.NeedsReply {
		t.Fatalf("expected EVENT_NOTICE FYI with needsReply=false, got: %+v", res3)
	}

	// 4. Configured irrelevant domain
	res4 := email.ClassifyDeterministic(makeTestMsg("4", "Thông báo định kỳ 11/2026", "Portal Admin", "notice@tax.gov.example", []string{"info@acme.example"}, "Thông báo tự động...", nil, ""), rules)
	if res4 == nil || res4.Category != "IRRELEVANT_ADMIN" || res4.Action != "archive" {
		t.Fatalf("expected IRRELEVANT_ADMIN/archive for configured irrelevant domain, got: %+v", res4)
	}

	// 5. OT sent to sales@ with NFD unicode (IMAP subject normalization)
	nfdOT := "[OT] Xa\u0301c nh\u00e2\u0323n OT d\u01b0\u0323 a\u0301n demo"
	res5 := email.ClassifyDeterministic(makeTestMsg("5", nfdOT, "Bob Dev", "bob@acme.example", []string{"sales@acme.example"}, "Hôm qua có support 2 hours", nil, ""), rules)
	if res5 == nil || res5.Category != "IRRELEVANT_ADMIN" {
		t.Fatalf("expected IRRELEVANT_ADMIN for NFD OT sent to sales@, got: %+v", res5)
	}

	// 6. Spoofed internal Return-Path phishing & Roundcube cpanel spoof
	res6a := email.ClassifyDeterministic(makeTestMsg("6a", "info@acme.example Email Quota Exceeded", "acme.example", "no-reply@acme.example", []string{"owner@acme.example"}, "Your mailbox quota exceeded", nil, "<bounce@evil-host.xyz>"), rules)
	if res6a == nil || res6a.Category != "PHISHING_SCAM" || res6a.ImapLabel != "AI_Phishing" {
		t.Fatalf("expected PHISHING_SCAM for spoofed Return-Path, got: %+v", res6a)
	}
	res6b := email.ClassifyDeterministic(makeTestMsg("6b", "Webmail Account Upgrade today", "Roundcube cpanel", "no-reply@accounts.google.com", []string{"owner@acme.example"}, "Upgrade your webmail", nil, "<no-reply@accounts.google.com>"), rules)
	if res6b == nil || res6b.Category != "PHISHING_SCAM" {
		t.Fatalf("expected PHISHING_SCAM for Roundcube spoof, got: %+v", res6b)
	}

	// 7. Real lead should fall through deterministic rules (nil) for AI classifier
	res7 := email.ClassifyDeterministic(makeTestMsg("7", "PartnerCo x ACME Corp", "Alice Tran", "alice@partner.example", []string{"sales@acme.example"}, "Hi ACME, let's collaborate on an AI platform.", nil, ""), rules)
	if res7 != nil {
		t.Fatalf("expected genuine lead to require AI classifier, got rule match: %+v", res7)
	}
}

func TestParseMIMEMessageAndStripHTML(t *testing.T) {
	rawEmail := strings.Join([]string{
		"From: =?UTF-8?B?Tmd1eeG7hW4gVsSDbiBB?= <partner@example.com>",
		"To: sales@acme.example",
		"Subject: =?UTF-8?B?SOG7o3AgdMOhYw==?= AI",
		"Message-ID: <mime-test-1@example.com>",
		"Content-Type: text/html; charset=UTF-8",
		"",
		"<html><style>body{}</style><body><p>Hello&nbsp;Partner</p><p>Line two</p></body></html>",
	}, "\r\n")

	parsed := email.ParseMIMEMessage([]byte(rawEmail))
	if parsed.Subject != "Hợp tác AI" {
		t.Fatalf("Subject = %q, want %q", parsed.Subject, "Hợp tác AI")
	}
	if parsed.FromEmail != "partner@example.com" {
		t.Fatalf("FromEmail = %q", parsed.FromEmail)
	}
	if !strings.Contains(parsed.BodyText, "Hello") || !strings.Contains(parsed.BodyText, "Line two") || strings.Contains(parsed.BodyText, "<p>") {
		t.Fatalf("unexpected stripped HTML BodyText: %q", parsed.BodyText)
	}
}

func TestJevAndOpenAIClients(t *testing.T) {
	// 1. Mock Jev System One server
	var jevPath, jevAuth, jevBody string
	jevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jevPath = r.URL.Path
		jevAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		jevBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "jev-1.14.0",
			"answers": {
				"category": {"type": "choice", "choice": "BUSINESS_LEAD", "confidence": 0.94, "probabilities": {"BUSINESS_LEAD": 0.94}},
				"is_spam_or_junk": {"type": "noul", "noul": 0.04},
				"is_phishing_or_spoof": {"type": "noul", "noul": 0.01},
				"is_irrelevant_tax_or_ot": {"type": "noul", "noul": 0.02},
				"needs_reply": {"type": "noul", "noul": 0.92}
			}
		}`))
	}))
	defer jevSrv.Close()

	jevClient := email.NewJevClient(email.JevConfig{
		BaseURL: jevSrv.URL,
		APIKey:  "jv_test_dummy_key",
		Model:   "jev-latest",
		Timeout: 10 * time.Second,
	}, "")

	leadMsg := makeTestMsg("7", "Need React + .NET team", "Alice Smith", "alice@acme-corp.example", []string{"sales@acme.example"}, "We want to outsource a SaaS platform.", nil, "")
	jevRes, err := jevClient.ClassifyOne(context.Background(), leadMsg)
	if err != nil {
		t.Fatalf("Jev ClassifyOne failed: %v", err)
	}
	if jevPath != "/v1/systemone" || jevAuth != "Bearer jv_test_dummy_key" {
		t.Fatalf("unexpected Jev request: path=%q auth=%q", jevPath, jevAuth)
	}
	if !strings.Contains(jevBody, `"policy_instructions"`) || !strings.Contains(jevBody, `"questions"`) {
		t.Fatalf("missing policy_instructions/questions in Jev payload: %s", jevBody)
	}
	if jevRes.Category != "BUSINESS_LEAD" || jevRes.Source != "jev" || jevRes.ImapLabel != "AI_Lead" || jevRes.NeedsReply == nil || !*jevRes.NeedsReply {
		t.Fatalf("unexpected Jev result: %+v", jevRes)
	}

	// 2. Mock OpenAI server testing 400 fallback when response_format is unsupported
	var oaiCalls int
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oaiCalls++
		b, _ := io.ReadAll(r.Body)
		if oaiCalls == 1 && strings.Contains(string(b), "response_format") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"response_format unsupported"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		inner := "```json\n{\"results\":[{\"id\":\"11:INBOX\",\"category\":\"URGENT_CLIENT_WORK\",\"priority\":\"HIGH\",\"confidence\":0.96,\"action\":\"star_keep\",\"target_folder\":\"INBOX\",\"reason\":\"Khách hàng cập nhật lịch\"}]}\n```"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": inner}},
			},
		})
	}))
	defer oaiSrv.Close()

	oaiClient := email.NewOpenAIClient(email.OpenAIConfig{
		BaseURL: oaiSrv.URL,
		APIKey:  "sk-test",
		Model:   "gpt-4o-mini",
		Timeout: 10 * time.Second,
	}, "")
	urgentMsg := makeTestMsg("11:INBOX", "Backlog Refinement", "Chris", "chris@client.example", []string{"owner@acme.example"}, "Let's review sprint backlog.", nil, "")
	oaiRes, err := oaiClient.ClassifyBatch(context.Background(), []email.EmailMessage{urgentMsg})
	if err != nil {
		t.Fatalf("OpenAI ClassifyBatch failed: %v", err)
	}
	if oaiCalls != 2 {
		t.Fatalf("expected 2 OpenAI attempts (400 fallback), got %d", oaiCalls)
	}
	if len(oaiRes) != 1 || oaiRes[0].Category != "URGENT_CLIENT_WORK" || oaiRes[0].ImapLabel != "AI_Client" {
		t.Fatalf("unexpected OpenAI result: %+v", oaiRes)
	}
}

func TestCacheAndAppendBlockedSender(t *testing.T) {
	tmpDir := t.TempDir()
	cachePath := filepath.Join(tmpDir, "classifier-cache.json")
	rulesPath := filepath.Join(tmpDir, "email-rules.json")
	if err := os.WriteFile(rulesPath, []byte(`{"internal_domains":["acme.example"],"protected_senders":["owner@acme.example"]}`), 0644); err != nil {
		t.Fatal(err)
	}

	c := email.NewClassificationCache(cachePath)
	msg := makeTestMsg("99:INBOX", "PartnerCo x ACME", "Alice", "alice@partner.example", nil, "Hi", nil, "")
	c.Put(msg, email.ClassifiedEmail{
		ID:           "99:INBOX",
		MessageID:    msg.MessageID,
		Category:     "BUSINESS_LEAD",
		Priority:     "HIGH",
		Confidence:   0.92,
		Action:       "star_keep",
		TargetFolder: "INBOX",
		ImapLabel:    "AI_Lead",
		Reason:       "Real lead",
		Source:       "jev",
	})
	if err := c.Save(); err != nil {
		t.Fatalf("Save cache failed: %v", err)
	}

	c2 := email.NewClassificationCache(cachePath)
	if c2.Count() != 1 {
		t.Fatalf("expected 1 cached entry after reload, got %d", c2.Count())
	}
	got, ok := c2.TryGet(msg)
	if !ok || got.Source != "cache" || got.Category != "BUSINESS_LEAD" {
		t.Fatalf("unexpected cached lookup: ok=%v got=%+v", ok, got)
	}
	if !c2.UpdateCategoryByID("99:INBOX", "SPAM_BOT", "Manual spam") {
		t.Fatal("UpdateCategoryByID returned false")
	}
	gotAfter, _ := c2.TryGet(msg)
	if gotAfter.Category != "SPAM_BOT" || gotAfter.ImapLabel != "AI_Spam" {
		t.Fatalf("unexpected updated cache category: %+v", gotAfter)
	}

	if email.AppendBlockedSender(rulesPath, "owner@acme.example") {
		t.Fatal("protected internal sender should not be blocked")
	}
	if !email.AppendBlockedSender(rulesPath, "SpAmMeR@Evil.Example") {
		t.Fatal("expected external spammer to be added to rules file")
	}
	reloadedRules := email.LoadRules(rulesPath)
	if len(reloadedRules.BlockedSenders) != 1 || reloadedRules.BlockedSenders[0] != "spammer@evil.example" {
		t.Fatalf("unexpected BlockedSenders: %+v", reloadedRules.BlockedSenders)
	}
}

func TestSyncAndIngestQueuesImportantEmailsAndBlazoTelemetry(t *testing.T) {
	var mu sync.Mutex
	var capturedBodies []string
	blazoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		capturedBodies = append(capturedBodies, string(raw))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer blazoSrv.Close()

	// Mock OpenAI classifier server for non-rule emails
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		inner := `{"results":[
			{"id":"12:INBOX","category":"BUSINESS_LEAD","priority":"HIGH","confidence":0.92,"action":"star_keep","target_folder":"INBOX","reason":"Đối tác đề xuất hợp tác AI"},
			{"id":"11:INBOX","category":"URGENT_CLIENT_WORK","priority":"HIGH","confidence":0.95,"action":"star_keep","target_folder":"INBOX","reason":"Khách hàng cập nhật lịch"}
		]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": inner}},
			},
		})
	}))
	defer oaiSrv.Close()

	tmpDir := t.TempDir()
	botFormBody := "From: Bot\nEmail: bot@mail.ru\n\nMessage Body:\nMostbet casino bonus\n"
	cfSpam := email.ParseContactForm(botFormBody)

	msgs := []email.EmailMessage{
		makeTestMsg("13:INBOX", "acme global site", "Bot", "noreply-form@acme.example", []string{"info@acme.example"}, botFormBody, cfSpam, ""),
		makeTestMsg("12:INBOX", "PartnerCo x ACME Corp", "Alice Tran", "alice@partner.example", []string{"sales@acme.example"}, "We want to collaborate on AI.", nil, ""),
		makeTestMsg("11:INBOX", "Backlog Refinement", "Chris", "chris@client.example", []string{"owner@acme.example"}, "Let's refine sprint backlog.", nil, ""),
	}
	mockClient := newMockMailboxClient(msgs...)

	cfg := &config.Config{
		EmailEnabled:             true,
		EmailAccount:             "imap:owner@acme.example",
		EmailMailbox:             "inbox",
		EmailClassifierProvider:  "openai",
		EmailFallbackToOpenAI:    true,
		EmailApplyLabels:         true,
		EmailAutoExecuteCleanup:  true,
		EmailMinConfidence:       0.85,
		EmailImportantCategories: []string{"URGENT_CLIENT_WORK", "BUSINESS_LEAD", "HR_INTERNAL"},
		EmailSeenFile:            filepath.Join(tmpDir, "seen.json"),
		EmailCacheFile:           filepath.Join(tmpDir, "classifier-cache.json"),
		EmailRulesFile:           filepath.Join(tmpDir, "email-rules.json"),
		EmailScanLimit:           20,
		EmailLLMBaseURL:          oaiSrv.URL,
		EmailLLMAPIKey:           "sk-test",
		EmailLLMModel:            "gpt-4o-mini",
		EmailLLMBatchSize:        20,
		EmailLLMConcurrency:      1,
		BlazoEnabled:             true,
		BlazoEndpoint:            blazoSrv.URL,
	}

	store := engine.NewStore(5 * time.Minute)
	wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
	dispatcher := engine.NewDispatcher(2, store, wm, nil)
	dispatcher.RegisterPipeline(&dummyPipeline{name: "email_triage"})
	dispatcher.Start()
	defer dispatcher.Shutdown()

	ingestor := email.NewIngestor(cfg, dispatcher, store).WithClient(mockClient)

	// 1. First sync classifies 3 messages (1 rule spam + 2 LLM important), applies labels, stars leads, moves spam, and queues 2 jobs
	res1, err := ingestor.SyncAndIngest(context.Background(), 20)
	if err != nil {
		t.Fatalf("SyncAndIngest 1 failed: %v", err)
	}
	if res1.TotalClassified != 3 || len(res1.QueuedJobIDs) != 2 {
		t.Fatalf("unexpected first sync result: %+v", res1)
	}
	if mockClient.appliedLabels["13:INBOX"] != "AI_Spam" || mockClient.appliedLabels["12:INBOX"] != "AI_Lead" || mockClient.appliedLabels["11:INBOX"] != "AI_Client" {
		t.Fatalf("unexpected applied IMAP labels: %+v", mockClient.appliedLabels)
	}
	if len(mockClient.starredIDs) != 2 || len(mockClient.movedIDs["Spam"]) != 1 || mockClient.movedIDs["Spam"][0] != "13:INBOX" {
		t.Fatalf("unexpected cleanup actions: starred=%v moved=%v", mockClient.starredIDs, mockClient.movedIDs)
	}

	// 2. Second sync skips already-seen emails
	res2, err := ingestor.SyncAndIngest(context.Background(), 20)
	if err != nil {
		t.Fatalf("SyncAndIngest 2 failed: %v", err)
	}
	if len(res2.QueuedJobIDs) != 0 || res2.SkippedSeen != 2 {
		t.Fatalf("expected 0 queued and 2 skipped on second sync, got: %+v", res2)
	}

	// 3. Test MarkSpam action updates rules + cache
	if _, err := ingestor.MarkSpam(context.Background(), "12:INBOX", "spammer@evil.example"); err != nil {
		t.Fatalf("MarkSpam failed: %v", err)
	}
	rulesAfter := email.LoadRules(cfg.EmailRulesFile)
	if len(rulesAfter.BlockedSenders) != 1 || rulesAfter.BlockedSenders[0] != "spammer@evil.example" {
		t.Fatalf("expected MarkSpam to persist blocked sender, got: %+v", rulesAfter.BlockedSenders)
	}

	// 4. Verify Blazo sync agent name
	deadline := time.Now().Add(2 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		mu.Lock()
		joined := strings.Join(capturedBodies, "\n")
		mu.Unlock()
		if strings.Contains(joined, "mail:owner@acme.example:sync") {
			found = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !found {
		mu.Lock()
		joined := strings.Join(capturedBodies, "\n")
		mu.Unlock()
		t.Fatalf("expected Blazo payload to contain mail:owner@acme.example:sync, got:\n%s", joined)
	}

	// 5. Verify LastSyncStatus reports native-go engine
	st := ingestor.LastSyncStatus()
	if st["engine"] != "native-go" || st["imap_configured"] != true || st["smtp_configured"] != true {
		t.Fatalf("unexpected LastSyncStatus: %+v", st)
	}
}
