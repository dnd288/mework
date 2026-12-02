package mezonbot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	mezon "github.com/quangledang23/mezon-sdk-go"

	"mework/internal/config"
	"mework/internal/engine"
	"mework/internal/githubpr"
)

func TestFormatPRReplyText(t *testing.T) {
	cfg := &config.Config{
		PRReplyTemplate: "Review PR {{pr_url}}:\n{{result}}",
	}
	rec := &ApprovalRecord{
		PRURL:  "https://github.com/org/repo/pull/42",
		Result: "LGTM",
	}

	got, err := FormatPRReplyText(cfg, rec)
	if err != nil {
		t.Fatalf("FormatPRReplyText failed: %v", err)
	}
	want := "Review PR https://github.com/org/repo/pull/42:\nLGTM"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	if _, err := FormatPRReplyText(cfg, &ApprovalRecord{Result: "   "}); err == nil {
		t.Fatal("expected error for empty review result")
	}

	longRec := &ApprovalRecord{Result: strings.Repeat("a", 5000)}
	truncated, err := FormatPRReplyText(cfg, longRec)
	if err != nil {
		t.Fatalf("FormatPRReplyText long failed: %v", err)
	}
	if mezon.UTF16Len(truncated) > 3800 {
		t.Fatalf("expected truncated UTF-16 length <= 3800, got %d", mezon.UTF16Len(truncated))
	}
}

func TestStatusReportsBotReplyModeWhenCLIDisabledAndBotConnected(t *testing.T) {
	store := engine.NewStore(0)
	approvals := NewApprovalStore()
	svc := NewService(&config.Config{MezonCLIBin: ""}, nil, store, approvals)
	svc.assistantClient = &mezon.MezonClient{}

	st := svc.Status()
	cliMap, ok := st["mezon_cli"].(map[string]any)
	if !ok {
		t.Fatalf("missing mezon_cli map in status: %+v", st)
	}
	if cliMap["state"] != "BOT_REPLY_MODE" {
		t.Fatalf("got state=%v, want BOT_REPLY_MODE", cliMap["state"])
	}
	if cliMap["binary_found"] != false {
		t.Fatalf("got binary_found=%v, want false", cliMap["binary_found"])
	}
}

func TestParsePRReviewOutputAndCard(t *testing.T) {
	raw := `===PR_SUMMARY===
Nâng cấp Messaging worker lên Go 1.26, xem [handler.go](file:///workspace/demo-app/handler.go#L10-L20).
===VERDICT===
REQUEST_CHANGES
===COMMENTS_OVERVIEW===
5 Blockers, 4 Majors. Link: https://github.com/acme/demo-app/pull/42
===MEZON_REPLY===
Mình đã review PR #42 (Request Changes).`

	summary, verdict, overview, reply := ParsePRReviewOutput(raw)
	if !strings.Contains(summary, "`handler.go`") || strings.Contains(summary, "file:///") {
		t.Fatalf("expected sanitized summary without file:///, got %q", summary)
	}
	if verdict != "REQUEST_CHANGES" {
		t.Fatalf("got verdict=%q, want REQUEST_CHANGES", verdict)
	}
	if !strings.Contains(overview, "5 Blockers") {
		t.Fatalf("unexpected overview: %q", overview)
	}
	if reply != "Mình đã review PR #42 (Request Changes)." {
		t.Fatalf("unexpected reply draft: %q", reply)
	}

	rec := &ApprovalRecord{
		JobID:              "job-1",
		PipelineName:       "pr_review",
		Status:             ApprovalPending,
		ChannelLabel:       "demo-review",
		SenderName:         "alice.dev",
		Project:            "demo-app",
		PRNumber:           42,
		Branch:             "main",
		PRSummary:          summary,
		PRVerdict:          verdict,
		PRCommentsOverview: overview,
		PRReplyDraft:       reply,
		Result:             raw,
	}
	card := BuildApprovalMessageContent(rec, "")
	if card.T != "" {
		t.Fatalf("expected empty plain text T to avoid duplicating embed content, got %q", card.T)
	}
	if len(card.Embed) == 0 || card.Embed[0].Title != "PR Review Request from alice.dev at #demo-review" {
		t.Fatalf("expected PR Review Request title with sender and channel, got %+v", card.Embed)
	}
	if !strings.Contains(card.Embed[0].Description, "📌 Tóm tắt PR:") || !strings.Contains(card.Embed[0].Description, "💬 Tổng quan Comments:") {
		t.Fatalf("expected structured sections in embed description, got %q", card.Embed[0].Description)
	}
	var replyInput *EmbedInputWrapper
	for _, f := range card.Embed[0].Fields {
		if f.Inputs != nil && f.Inputs.ID == "reply_content" {
			replyInput = f.Inputs
		}
	}
	if replyInput == nil || !replyInput.Component.Textarea || replyInput.Component.DefaultValue != reply {
		t.Fatalf("expected editable textarea field pre-filled with reply draft, got %+v", replyInput)
	}
	formattedReply, err := FormatPRReplyText(&config.Config{PRReplyTemplate: "Ignored:\n{{result}}"}, rec)
	if err != nil {
		t.Fatalf("FormatPRReplyText failed: %v", err)
	}
	if formattedReply != reply {
		t.Fatalf("expected PRReplyDraft directly, got %q", formattedReply)
	}
}

func TestHandleIncomingMessageDoesNotTriggerOnPrevOwnerSenderOrGenericPhrase(t *testing.T) {
	tmpDir := t.TempDir()
	demoDir := filepath.Join(tmpDir, "demo-app")
	if err := os.MkdirAll(filepath.Join(demoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}

	ownerID := "1000000000000000001"
	clanID := "1000000000000000010"
	channelID := "1000000000000000020"

	cfg := &config.Config{
		ShadowBotEnabled:      true,
		MezonOwnerID:          ownerID,
		MezonOwnerUsername:    "alex.dev",
		MezonRequireMention:   true,
		MezonTargetClanID:     clanID,
		MezonChannelAllowlist: []string{channelID},
		RepoMap:               map[string]string{"demo-app": demoDir},
		BlazoEnabled:          false,
	}

	store := engine.NewStore(5 * time.Minute)
	wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
	dispatcher := engine.NewDispatcher(1, store, wm, nil)
	approvals := NewApprovalStore()
	svc := NewService(cfg, dispatcher, store, approvals)
	svc.prFetcher = func(context.Context, string) (*githubpr.PRMetadata, error) {
		return &githubpr.PRMetadata{State: "OPEN", AuthorLogin: "bob-dev"}, nil
	}
	svc.ghLoginResolver = func(context.Context) (string, error) {
		return "alex-gh", nil
	}

	// 1. Owner speaks earlier in the channel.
	svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
		ClanID:    clanID,
		ChannelID: channelID,
		MessageID: "1001",
		SenderID:  ownerID,
		Username:  "alex.dev",
		Content:   json.RawMessage(`{"t":"ok em"}`),
	})

	// 2. bob.dev posts a generic PR review request without mentioning alex.dev or replying to him.
	svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
		ClanID:      clanID,
		ChannelID:   channelID,
		MessageID:   "1002",
		SenderID:    "1000000000000000091",
		Username:    "bobdev",
		ClanNick:    "bob.dev",
		DisplayName: "bob.dev",
		Content:     json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/101\nEm nhờ anh review PR giúp em ạ"}`),
	})

	svc.mu.RLock()
	triggersAfterGeneric := svc.shadowPRTriggers
	svc.mu.RUnlock()
	if triggersAfterGeneric != 0 {
		t.Fatalf("expected 0 PR triggers after generic unmentioned message, got %d", triggersAfterGeneric)
	}
	if state, _ := store.TryAcquire("pr_review:demo-app:101"); state != engine.Acquired {
		t.Fatalf("expected pr_review:demo-app:101 not to be acquired by unmentioned message, got state=%v", state)
	}
	store.Invalidate("pr_review:demo-app:101")

	// 3. Explicit mention of anh alex in text DOES trigger.
	svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
		ClanID:      clanID,
		ChannelID:   channelID,
		MessageID:   "1003",
		SenderID:    "1000000000000000091",
		Username:    "bobdev",
		ClanNick:    "bob.dev",
		DisplayName: "bob.dev",
		Content:     json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/102\nEm nhờ anh alex review PR giúp em ạ"}`),
	})

	svc.mu.RLock()
	triggersAfterMention := svc.shadowPRTriggers
	svc.mu.RUnlock()
	if triggersAfterMention != 1 {
		t.Fatalf("expected 1 PR trigger after explicit mention, got %d", triggersAfterMention)
	}
	if state, _ := store.TryAcquire("pr_review:demo-app:102"); state != engine.AlreadyRunning {
		t.Fatalf("expected pr_review:demo-app:102 to be acquired/running, got state=%v", state)
	}

	// 4. Structured Mention targeting ownerID DOES trigger.
	svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
		ClanID:      clanID,
		ChannelID:   channelID,
		MessageID:   "1004",
		SenderID:    "1000000000000000091",
		Username:    "bobdev",
		ClanNick:    "bob.dev",
		DisplayName: "bob.dev",
		Mentions:    []mezon.Mention{{UserID: ownerID, Username: "alex.dev"}},
		Content:     json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/103\nEm nhờ anh review PR giúp em ạ"}`),
	})

	svc.mu.RLock()
	triggersAfterStructured := svc.shadowPRTriggers
	svc.mu.RUnlock()
	if triggersAfterStructured != 2 {
		t.Fatalf("expected 2 PR triggers after structured mention, got %d", triggersAfterStructured)
	}
}

func TestHandleIncomingOwnerSelfReplyAndGitHubGuards(t *testing.T) {
	tmpDir := t.TempDir()
	demoDir := filepath.Join(tmpDir, "demo-app")
	if err := os.MkdirAll(filepath.Join(demoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}

	ownerID := "1000000000000000001"
	botID := "1000000000000000002"
	clanID := "1000000000000000010"
	channelID := "1000000000000000020"

	newTestSvc := func(fetcher githubpr.Fetcher) (*Service, *engine.Store) {
		cfg := &config.Config{
			ShadowBotEnabled:      true,
			MezonOwnerID:          ownerID,
			MezonBotID:            botID,
			MezonOwnerUsername:    "alex.dev",
			MezonRequireMention:   true,
			MezonTargetClanID:     clanID,
			MezonChannelAllowlist: []string{channelID},
			RepoMap:               map[string]string{"demo-app": demoDir},
			BlazoEnabled:          false,
		}
		store := engine.NewStore(5 * time.Minute)
		wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
		dispatcher := engine.NewDispatcher(1, store, wm, nil)
		svc := NewService(cfg, dispatcher, store, NewApprovalStore())
		svc.prFetcher = fetcher
		svc.ghLoginResolver = func(context.Context) (string, error) {
			return "alex-gh", nil
		}
		return svc, store
	}

	t.Run("owner self-reply is ignored unless explicit command or bot mention", func(t *testing.T) {
		svc, store := newTestSvc(func(context.Context, string) (*githubpr.PRMetadata, error) {
			return &githubpr.PRMetadata{State: "OPEN", AuthorLogin: "other-dev", RequestedReviewers: []string{"alex-gh"}}, nil
		})

		// Owner replies to own message with a PR URL: must NOT trigger.
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:     clanID,
			ChannelID:  channelID,
			MessageID:  "2001",
			SenderID:   ownerID,
			Username:   "alex.dev",
			References: []mezon.MessageRef{{MessageSenderID: ownerID, MessageSenderUsername: "alex.dev"}},
			Content:    json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/110 nhờ anh alex check"}`),
		})
		if svc.shadowPRTriggers != 0 {
			t.Fatalf("expected 0 triggers on owner self-reply, got %d", svc.shadowPRTriggers)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:110"); st != engine.Acquired {
			t.Fatalf("expected PR 110 not acquired on owner self-reply")
		}
		store.Invalidate("pr_review:demo-app:110")

		// Owner sends explicit *review command: MUST trigger even though owner authored PR.
		svc.prFetcher = func(context.Context, string) (*githubpr.PRMetadata, error) {
			return &githubpr.PRMetadata{State: "OPEN", AuthorLogin: "alex-gh"}, nil
		}
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:    clanID,
			ChannelID: channelID,
			MessageID: "2002",
			SenderID:  ownerID,
			Username:  "alex.dev",
			Content:   json.RawMessage(`{"t":"*review demo-app 111"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("expected 1 trigger on explicit *review command, got %d", svc.shadowPRTriggers)
		}

		// Owner mentions bot ID with PR URL: MUST trigger.
		svc.prFetcher = func(context.Context, string) (*githubpr.PRMetadata, error) {
			return &githubpr.PRMetadata{State: "OPEN", AuthorLogin: "other-dev"}, nil
		}
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:    clanID,
			ChannelID: channelID,
			MessageID: "2003",
			SenderID:  ownerID,
			Username:  "alex.dev",
			Mentions:  []mezon.Mention{{UserID: botID, Username: "assistant-bot"}},
			Content:   json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/112"}`),
		})
		if svc.shadowPRTriggers != 2 {
			t.Fatalf("expected 2 triggers after owner bot-mention, got %d", svc.shadowPRTriggers)
		}
	})

	t.Run("GitHub reviewRequests fallback and OPEN/author guards", func(t *testing.T) {
		svc, _ := newTestSvc(func(_ context.Context, prURL string) (*githubpr.PRMetadata, error) {
			switch {
			case strings.HasSuffix(prURL, "/121"):
				return &githubpr.PRMetadata{Number: 121, State: "OPEN", AuthorLogin: "carol-dev", RequestedReviewers: []string{"alex-gh"}}, nil
			case strings.HasSuffix(prURL, "/122"):
				return &githubpr.PRMetadata{Number: 122, State: "OPEN", AuthorLogin: "dave-dev", RequestedReviewers: []string{"erin-dev"}}, nil
			case strings.HasSuffix(prURL, "/123"):
				return &githubpr.PRMetadata{Number: 123, State: "OPEN", AuthorLogin: "carol-dev", RequestedReviewers: []string{"alex-gh"}}, nil
			case strings.HasSuffix(prURL, "/124"):
				return &githubpr.PRMetadata{Number: 124, State: "MERGED", AuthorLogin: "carol-dev", RequestedReviewers: []string{"alex-gh"}}, nil
			case strings.HasSuffix(prURL, "/125"):
				return &githubpr.PRMetadata{Number: 125, State: "OPEN", AuthorLogin: "alex-gh"}, nil
			case strings.HasSuffix(prURL, "/126"):
				return &githubpr.PRMetadata{Number: 126, State: "OPEN", AuthorLogin: "carol-dev", RequestedReviewers: nil}, nil
			default:
				return nil, fmt.Errorf("unexpected URL %s", prURL)
			}
		})

		// 121: unmentioned in text, requested on GitHub -> triggers!
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID: clanID, ChannelID: channelID, MessageID: "3001", SenderID: "9001", Username: "carol",
			Content: json.RawMessage(`{"t":"dạ a ơi nhờ a review giúp em https://github.com/acme/demo-app/pull/121"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("121 should trigger via GitHub reviewRequests, got triggers=%d", svc.shadowPRTriggers)
		}

		// 122: unmentioned in text, requested another reviewer -> ignored!
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID: clanID, ChannelID: channelID, MessageID: "3002", SenderID: "9002", Username: "dave",
			Content: json.RawMessage(`{"t":"Em nhờ anh review PR giúp em ạ https://github.com/acme/demo-app/pull/122"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("122 requested another reviewer and must be ignored, got triggers=%d", svc.shadowPRTriggers)
		}

		// 123: requested on GitHub, but Mezon message explicitly @mentions another dev -> ignored!
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID: clanID, ChannelID: channelID, MessageID: "3003", SenderID: "9001", Username: "carol",
			Mentions: []mezon.Mention{{UserID: "9999", Username: "erin.dev"}},
			Content:  json.RawMessage(`{"t":"@erin.dev check giúp em https://github.com/acme/demo-app/pull/123"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("123 explicitly @mentions another user and must be ignored, got triggers=%d", svc.shadowPRTriggers)
		}

		// 124: explicitly mentions owner, but PR is MERGED -> ignored!
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID: clanID, ChannelID: channelID, MessageID: "3004", SenderID: "9001", Username: "carol",
			Mentions: []mezon.Mention{{UserID: ownerID, Username: "alex.dev"}},
			Content:  json.RawMessage(`{"t":"@alex.dev review giúp em https://github.com/acme/demo-app/pull/124"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("124 is MERGED and must be ignored, got triggers=%d", svc.shadowPRTriggers)
		}

		// 125: explicitly mentions owner, but PR is authored by owner -> ignored!
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID: clanID, ChannelID: channelID, MessageID: "3005", SenderID: "9001", Username: "carol",
			Mentions: []mezon.Mention{{UserID: ownerID, Username: "alex.dev"}},
			Content:  json.RawMessage(`{"t":"@alex.dev xem PR của anh https://github.com/acme/demo-app/pull/125"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("125 is authored by owner and must be ignored, got triggers=%d", svc.shadowPRTriggers)
		}

		// 126: explicitly mentions owner, OPEN, empty reviewRequests -> triggers!
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID: clanID, ChannelID: channelID, MessageID: "3006", SenderID: "9001", Username: "carol",
			Mentions: []mezon.Mention{{UserID: ownerID, Username: "alex.dev"}},
			Content:  json.RawMessage(`{"t":"@alex.dev review giúp em https://github.com/acme/demo-app/pull/126"}`),
		})
		if svc.shadowPRTriggers != 2 {
			t.Fatalf("126 should trigger when explicitly mentioned & OPEN, got triggers=%d", svc.shadowPRTriggers)
		}
	})

	t.Run("NotifyJobCompleted marks ErrPRNotOpen as dismissed", func(t *testing.T) {
		svc, _ := newTestSvc(nil)
		job := engine.Job{
			ID:             "pr_review-closed-1",
			IdempotencyKey: "pr_review:demo-app:124",
			PipelineName:   "pr_review",
			Payload: map[string]any{
				"project":   "demo-app",
				"pr_number": 124,
			},
		}
		svc.NotifyJobCompleted(job, "", fmt.Errorf("%w: PR #124 is MERGED", githubpr.ErrPRNotOpen))
		rec, ok := svc.Approvals().Get(job.ID)
		if !ok {
			t.Fatalf("expected approval record to be saved")
		}
		if rec.Status != ApprovalDismissed {
			t.Fatalf("expected status %s, got %s", ApprovalDismissed, rec.Status)
		}
	})
}

func TestSplitTextByMaxBytes(t *testing.T) {
	// Vietnamese multi-byte text across paragraphs and lines.
	para1 := strings.Repeat("Tiếng Việt có dấu rất dài và nhiều ký tự. ", 25)
	para2 := strings.Repeat("Đoạn hai tiếp tục phân tích chi tiết PostgreSQL 17.\n", 20)
	longWord := strings.Repeat("á", 500) // 1000 bytes without spaces
	input := para1 + "\n\n" + para2 + "\n" + longWord

	chunks := SplitTextByMaxBytes(input, 450)
	if len(chunks) < 4 {
		t.Fatalf("expected >= 4 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if !utf8.ValidString(c) {
			t.Fatalf("chunk %d is not valid UTF-8", i)
		}
		if len(c) > 450 {
			t.Fatalf("chunk %d exceeds 450 bytes: len=%d", i, len(c))
		}
	}
}

func TestBuildApprovalMessagesSplitsOversizedCard(t *testing.T) {
	t.Run("PR 201 sized payload splits into detail embed(s) plus compact action card", func(t *testing.T) {
		rec := &ApprovalRecord{
			JobID:              "pr_review-201",
			PipelineName:       "pr_review",
			Status:             ApprovalPending,
			ChannelLabel:       "5-PR",
			SenderName:         "bob.dev",
			Project:            "demo-app",
			PRNumber:           201,
			Branch:             "HEAD",
			PRURL:              "https://github.com/acme/demo-app/pull/201",
			PRSummary:          strings.Repeat("PR #201 nâng cấp worker pool và messaging infrastructure lên Go 1.26, loại bỏ SDK cũ và sửa các lỗi transaction isolation. ", 5),
			PRVerdict:          "REQUEST_CHANGES",
			PRCommentsOverview: "2 Blockers, 2 Majors, 2 Minors — https://github.com/acme/demo-app/pull/201#pullrequestreview-1002\n\n" + strings.Repeat("- Blocker: Thiếu timeout context ở `JobWorker.ProcessQueue` và tắt TLS verify trong cấu hình prod.\n", 11),
			PRReplyDraft:       strings.Repeat("Mình đã re-review PR #201 với verdict Request Changes nha. Vẫn còn 2 Blocker ở `ProcessQueue` và cấu hình TLS prod cần xử lý trước khi approve. ", 7),
			UpdatedAt:          time.Now(),
		}

		msgs := BuildApprovalMessages(rec, "")
		if len(msgs) < 2 {
			t.Fatalf("expected oversized PR #201 card to split into >= 2 messages, got %d", len(msgs))
		}
		for i, m := range msgs {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatalf("marshal part %d failed: %v", i, err)
			}
			if len(b) > MaxMezonContentBytes {
				t.Fatalf("part %d exceeds MaxMezonContentBytes (%d > %d)", i, len(b), MaxMezonContentBytes)
			}
			if i < len(msgs)-1 && len(m.Components) > 0 {
				t.Fatalf("detail part %d must not carry action buttons", i)
			}
		}

		last := msgs[len(msgs)-1]
		if len(last.Components) == 0 {
			t.Fatalf("expected final card to contain action buttons")
		}
		var hasReplyInput bool
		for _, f := range last.Embed[0].Fields {
			if f.Inputs != nil && f.Inputs.ID == "reply_content" {
				hasReplyInput = true
			}
		}
		if !hasReplyInput {
			t.Fatalf("expected final card to preserve reply_content textarea")
		}

		var allDetailDesc strings.Builder
		for i := 0; i < len(msgs)-1; i++ {
			allDetailDesc.WriteString(msgs[i].Embed[0].Description)
			allDetailDesc.WriteString("\n")
		}
		if !strings.Contains(allDetailDesc.String(), "JobWorker.ProcessQueue") {
			t.Fatalf("expected detail messages to preserve full overview content")
		}

		singleUpdated := BuildApprovalMessageContent(rec, "✅ Đã cập nhật")
		if b, _ := json.Marshal(singleUpdated); len(b) > MaxMezonContentBytes {
			t.Fatalf("BuildApprovalMessageContent exceeded limit: %d > %d", len(b), MaxMezonContentBytes)
		}
	})

	t.Run("extreme PR with huge overview and huge draft fits all parts and keeps full draft in detail", func(t *testing.T) {
		rec := &ApprovalRecord{
			JobID:              "pr_review-huge",
			PipelineName:       "pr_review",
			Status:             ApprovalPending,
			ChannelLabel:       "5-PR",
			SenderName:         "bob.dev",
			Project:            "demo-app",
			PRNumber:           9999,
			Branch:             "HEAD",
			PRURL:              "https://github.com/acme/demo-app/pull/9999",
			PRSummary:          "Tóm tắt ngắn PR #9999.",
			PRVerdict:          "REQUEST_CHANGES",
			PRCommentsOverview: strings.Repeat("Chi tiết nhận xét tiếng Việt dài rất nhiều dòng để kiểm tra chia nhiều embed. ", 90),
			PRReplyDraft:       strings.Repeat("Nội dung reply rất dài bằng tiếng Việt có dấu để test cắt bớt trên action card. ", 40),
			UpdatedAt:          time.Now(),
		}

		msgs := BuildApprovalMessages(rec, "")
		if len(msgs) < 3 {
			t.Fatalf("expected extreme PR to split into >= 3 messages, got %d", len(msgs))
		}
		var combinedDetails strings.Builder
		for i, m := range msgs {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatalf("marshal part %d failed: %v", i, err)
			}
			if len(b) > MaxMezonContentBytes {
				t.Fatalf("part %d exceeded MaxMezonContentBytes: %d > %d", i, len(b), MaxMezonContentBytes)
			}
			if i < len(msgs)-1 {
				combinedDetails.WriteString(m.Embed[0].Description)
			}
		}
		if !strings.Contains(combinedDetails.String(), "✍️ Nội dung reply đầy đủ:") {
			t.Fatalf("expected trimmed draft to be preserved in full inside detail embeds")
		}
	})

	t.Run("oversized email_triage splits cleanly", func(t *testing.T) {
		rec := &ApprovalRecord{
			JobID:           "email_triage-huge",
			PipelineName:    "email_triage",
			Status:          ApprovalPending,
			EmailID:         "101:INBOX",
			EmailCategory:   "URGENT_CLIENT_WORK",
			EmailPriority:   "HIGH",
			EmailSubject:    "Urgent Architecture Review",
			EmailFrom:       "Client <client@example.com>",
			EmailReplyTo:    "client@example.com",
			EmailReason:     "Khách hàng gửi spec dài cần phản hồi",
			EmailSummary:    strings.Repeat("Tóm tắt email rất dài bằng tiếng Việt để kiểm tra split embed. ", 50),
			EmailDraftReply: strings.Repeat("Hi Client, thank you for your detailed specification and feedback. ", 45),
			UpdatedAt:       time.Now(),
		}
		msgs := BuildApprovalMessages(rec, "")
		if len(msgs) < 2 {
			t.Fatalf("expected oversized email card to split into >= 2 messages, got %d", len(msgs))
		}
		for i, m := range msgs {
			if b, _ := json.Marshal(m); len(b) > MaxMezonContentBytes {
				t.Fatalf("email part %d exceeded limit: %d > %d", i, len(b), MaxMezonContentBytes)
			}
		}
		if len(msgs[len(msgs)-1].Components) == 0 {
			t.Fatalf("expected action buttons on final email card")
		}
	})
}

func TestHandleIncomingMultiplePRLinksInOneMessage(t *testing.T) {
	tmpDir := t.TempDir()
	demoDir := filepath.Join(tmpDir, "demo-app")
	if err := os.MkdirAll(filepath.Join(demoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}

	ownerID := "1000000000000000001"
	clanID := "1000000000000000010"
	channelID := "1000000000000000020"

	newTestSvc := func(fetcher githubpr.Fetcher) (*Service, *engine.Store) {
		cfg := &config.Config{
			ShadowBotEnabled:      true,
			MezonOwnerID:          ownerID,
			MezonOwnerUsername:    "alex.dev",
			MezonRequireMention:   true,
			MezonTargetClanID:     clanID,
			MezonChannelAllowlist: []string{channelID},
			RepoMap:               map[string]string{"demo-app": demoDir},
			BlazoEnabled:          false,
		}
		store := engine.NewStore(5 * time.Minute)
		wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
		dispatcher := engine.NewDispatcher(1, store, wm, nil)
		svc := NewService(cfg, dispatcher, store, NewApprovalStore())
		svc.prFetcher = fetcher
		svc.ghLoginResolver = func(context.Context) (string, error) {
			return "alex-gh", nil
		}
		return svc, store
	}

	t.Run("reply with 2 OPEN PRs queues both in order", func(t *testing.T) {
		svc, store := newTestSvc(func(_ context.Context, prURL string) (*githubpr.PRMetadata, error) {
			return &githubpr.PRMetadata{State: "OPEN", AuthorLogin: "carol-gh"}, nil
		})

		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:     clanID,
			ChannelID:  channelID,
			MessageID:  "4001",
			SenderID:   "1000000000000000092",
			Username:   "caroldev",
			ClanNick:   "carol.dev",
			References: []mezon.MessageRef{{MessageSenderID: ownerID, MessageSenderUsername: "alex.dev"}},
			Content:    json.RawMessage(`{"t":"dạ a ơi, nhờ a review giúp em 2 PR improve logs với ạ\nhttps://github.com/acme/demo-app/pull/131\nhttps://github.com/acme/demo-app/pull/132"}`),
		})
		if svc.shadowPRTriggers != 2 {
			t.Fatalf("expected 2 PR triggers, got %d", svc.shadowPRTriggers)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:131"); st != engine.AlreadyRunning {
			t.Fatalf("expected PR 131 acquired/running, got %v", st)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:132"); st != engine.AlreadyRunning {
			t.Fatalf("expected PR 132 acquired/running, got %v", st)
		}
	})

	t.Run("mixed MERGED first + OPEN second queues only OPEN PR", func(t *testing.T) {
		svc, store := newTestSvc(func(_ context.Context, prURL string) (*githubpr.PRMetadata, error) {
			if strings.HasSuffix(prURL, "/133") {
				return &githubpr.PRMetadata{Number: 133, State: "MERGED", AuthorLogin: "dave-gh"}, nil
			}
			return &githubpr.PRMetadata{Number: 134, State: "OPEN", AuthorLogin: "dave-gh"}, nil
		})

		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:     clanID,
			ChannelID:  channelID,
			MessageID:  "4002",
			SenderID:   "1000000000000000093",
			Username:   "davedev",
			References: []mezon.MessageRef{{MessageSenderID: ownerID, MessageSenderUsername: "alex.dev"}},
			Content:    json.RawMessage(`{"t":"nhờ a review 2 PR\nhttps://github.com/acme/demo-app/pull/133\nhttps://github.com/acme/demo-app/pull/134"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("expected 1 PR trigger (only OPEN #134), got %d", svc.shadowPRTriggers)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:133"); st != engine.Acquired {
			t.Fatalf("expected MERGED #133 not acquired, got %v", st)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:134"); st != engine.AlreadyRunning {
			t.Fatalf("expected OPEN #134 acquired, got %v", st)
		}
	})

	t.Run("unmentioned 2-PR message queues only the PR requesting owner on GitHub", func(t *testing.T) {
		svc, store := newTestSvc(func(_ context.Context, prURL string) (*githubpr.PRMetadata, error) {
			if strings.HasSuffix(prURL, "/131") {
				return &githubpr.PRMetadata{Number: 131, State: "OPEN", AuthorLogin: "carol", RequestedReviewers: []string{"erin-dev"}}, nil
			}
			return &githubpr.PRMetadata{Number: 132, State: "OPEN", AuthorLogin: "carol", RequestedReviewers: []string{"alex-gh"}}, nil
		})

		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:    clanID,
			ChannelID: channelID,
			MessageID: "4003",
			SenderID:  "1000000000000000092",
			Username:  "caroldev",
			Content:   json.RawMessage(`{"t":"nhờ a review 2 PR\nhttps://github.com/acme/demo-app/pull/131\nhttps://github.com/acme/demo-app/pull/132"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("expected 1 PR trigger (#132 only), got %d", svc.shadowPRTriggers)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:131"); st != engine.Acquired {
			t.Fatalf("expected #131 not acquired, got %v", st)
		}
		if st, _ := store.TryAcquire("pr_review:demo-app:132"); st != engine.AlreadyRunning {
			t.Fatalf("expected #132 acquired, got %v", st)
		}
	})

	t.Run("duplicate PR link in one message queues only once", func(t *testing.T) {
		svc, _ := newTestSvc(func(context.Context, string) (*githubpr.PRMetadata, error) {
			return &githubpr.PRMetadata{Number: 135, State: "OPEN", AuthorLogin: "frank-dev"}, nil
		})

		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:    clanID,
			ChannelID: channelID,
			MessageID: "4004",
			SenderID:  "123",
			Username:  "frank",
			Mentions:  []mezon.Mention{{UserID: ownerID, Username: "alex.dev"}},
			Content:   json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/135 và https://github.com/acme/demo-app/pull/135"}`),
		})
		if svc.shadowPRTriggers != 1 {
			t.Fatalf("expected 1 trigger for duplicated link, got %d", svc.shadowPRTriggers)
		}
	})
}

func TestIgnoreNegativeClanIDs(t *testing.T) {
	t.Run("isNegativeClanID and isIgnoredClanID", func(t *testing.T) {
		cases := []struct {
			id      string
			neg     bool
			ignored bool
		}{
			{id: "1000000000000000010", neg: false, ignored: false},
			{id: "0", neg: false, ignored: true},
			{id: "", neg: false, ignored: true},
			{id: "   ", neg: false, ignored: true},
			{id: "-1000000000000000001", neg: true, ignored: true},
			{id: " -1 ", neg: true, ignored: true},
			{id: "-abc", neg: false, ignored: false},
			{id: "abc", neg: false, ignored: false},
		}
		for _, tc := range cases {
			if got := isNegativeClanID(tc.id); got != tc.neg {
				t.Fatalf("isNegativeClanID(%q) = %v, want %v", tc.id, got, tc.neg)
			}
			if got := isIgnoredClanID(tc.id); got != tc.ignored {
				t.Fatalf("isIgnoredClanID(%q) = %v, want %v", tc.id, got, tc.ignored)
			}
		}
	})

	t.Run("collectClientClans filters pseudo and negative DM clans", func(t *testing.T) {
		clans := mezon.NewCacheManager[string, *mezon.Clan](func(string) (*mezon.Clan, error) {
			return nil, mezon.ErrNotFound
		}, 0)
		clans.Set("0", &mezon.Clan{ID: "0", Name: "unknown"})
		clans.Set("-1000000000000000001", &mezon.Clan{ID: "-1000000000000000001", Name: "unknown"})
		clans.Set("-1000000000000000002", &mezon.Clan{ID: "-1000000000000000002", Name: "unknown"})
		clans.Set("1000000000000000010", &mezon.Clan{ID: "1000000000000000010", Name: "TeamWorkspace"})
		clans.Set("1000000000000000011", &mezon.Clan{ID: "1000000000000000011", Name: "Personal"})

		client := &mezon.MezonClient{Clans: clans}
		got := collectClientClans(client)
		if len(got) != 2 {
			t.Fatalf("expected 2 non-DM clans, got %d (%+v)", len(got), got)
		}
		if got[0]["id"] != "1000000000000000011" || got[0]["name"] != "Personal" {
			t.Fatalf("unexpected first clan: %+v", got[0])
		}
		if got[1]["id"] != "1000000000000000010" || got[1]["name"] != "TeamWorkspace" {
			t.Fatalf("unexpected second clan: %+v", got[1])
		}
	})

	t.Run("handleIncomingChannelMessage ignores negative clan_id messages", func(t *testing.T) {
		tmpDir := t.TempDir()
		demoDir := filepath.Join(tmpDir, "demo-app")
		if err := os.MkdirAll(filepath.Join(demoDir, ".git"), 0755); err != nil {
			t.Fatal(err)
		}

		cfg := &config.Config{
			ShadowBotEnabled:      true,
			MezonTargetClanID:     "*",
			MezonChannelAllowlist: nil,
			MezonRequireMention:   false,
			RepoMap:               map[string]string{"demo-app": demoDir},
			BlazoEnabled:          false,
		}
		store := engine.NewStore(5 * time.Minute)
		wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
		dispatcher := engine.NewDispatcher(1, store, wm, nil)
		svc := NewService(cfg, dispatcher, store, NewApprovalStore())

		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:    "-1000000000000000001",
			ChannelID: "999999",
			MessageID: "dm-msg-1",
			SenderID:  "123456",
			Username:  "alice",
			Content:   json.RawMessage(`{"t":"https://github.com/acme/demo-app/pull/135"}`),
		})
		svc.handleIncomingChannelMessage(&mezon.ChannelMessage{
			ClanID:    "-1000000000000000001",
			ChannelID: "999999",
			MessageID: "dm-msg-2",
			SenderID:  "123456",
			Username:  "alice",
			Content:   json.RawMessage(`{"t":"*mail"}`),
		})

		if svc.shadowMessagesSeen != 0 {
			t.Fatalf("expected shadowMessagesSeen=0 for negative clan IDs, got %d", svc.shadowMessagesSeen)
		}
		if svc.shadowPRTriggers != 0 {
			t.Fatalf("expected shadowPRTriggers=0 for negative clan IDs, got %d", svc.shadowPRTriggers)
		}
		if svc.shadowMailCmds != 0 {
			t.Fatalf("expected shadowMailCmds=0 for negative clan IDs, got %d", svc.shadowMailCmds)
		}
		if svc.shadowLastMsgPreview != "" {
			t.Fatalf("expected shadowLastMsgPreview empty, got %q", svc.shadowLastMsgPreview)
		}
		if svc.seenMsgIDs["dm-msg-1"] || svc.seenMsgIDs["dm-msg-2"] {
			t.Fatalf("expected negative clan message IDs not recorded in seenMsgIDs, got %+v", svc.seenMsgIDs)
		}
	})
}
