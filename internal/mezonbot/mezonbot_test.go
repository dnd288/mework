package mezonbot_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mezon "github.com/quangledang23/mezon-sdk-go"

	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/engine"
	"mework/internal/mezonbot"
	"mework/internal/pipelines"
)

type fakeMailClient struct {
	moves []struct {
		ID     string
		Folder string
		Label  string
	}
	sends []struct {
		To      string
		Subject string
		Body    string
	}
}

func (f *fakeMailClient) AccountID() string          { return "test:fake" }
func (f *fakeMailClient) AccountInfo() email.AccountConfig { return email.AccountConfig{AccountID: "test:fake"} }
func (f *fakeMailClient) EnsureStandardFolders(context.Context) ([]string, error) { return nil, nil }
func (f *fakeMailClient) LoadMessages(context.Context, string, int, int) ([]email.EmailMessage, error) {
	return nil, nil
}
func (f *fakeMailClient) ReadMessage(context.Context, string) (string, string, error) {
	return "fake", "fake body", nil
}
func (f *fakeMailClient) ApplyLabels(context.Context, map[string]string) (map[string]int, error) {
	return nil, nil
}
func (f *fakeMailClient) ModifyMessages(context.Context, []string, []string, []string) error { return nil }
func (f *fakeMailClient) MoveMessage(_ context.Context, id, targetLogicalFolder, imapLabel string) error {
	f.moves = append(f.moves, struct {
		ID     string
		Folder string
		Label  string
	}{ID: id, Folder: targetLogicalFolder, Label: imapLabel})
	return nil
}
func (f *fakeMailClient) SendEmail(_ context.Context, to, subject, body string) error {
	f.sends = append(f.sends, struct {
		To      string
		Subject string
		Body    string
	}{To: to, Subject: subject, Body: body})
	return nil
}

func setupFakeGitRepo(t *testing.T, baseDir, name string) string {
	t.Helper()
	repoDir := filepath.Join(baseDir, name)
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	return repoDir
}

func TestParsePRTrigger(t *testing.T) {
	baseDir := t.TempDir()
	apiPath := setupFakeGitRepo(t, baseDir, "backend-api")
	assistPath := setupFakeGitRepo(t, baseDir, "demo-service")
	desktopPath := setupFakeGitRepo(t, baseDir, "desktop-client")

	cfg := &config.Config{
		ReposBaseDir: baseDir,
		RepoMap: map[string]string{
			"custom-alias": assistPath,
		},
		ChannelRepoMap: map[string]string{
			"ch_api": apiPath,
		},
	}

	t.Run("GitHub PR URL with branch hint", func(t *testing.T) {
		msg := "@alex nhờ anh review giúp PR này nhé https://github.com/acme/backend-api/pull/42 branch: feat/auth"
		trig, err := mezonbot.ParsePRTrigger(cfg, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if trig == nil || trig.Project != "backend-api" || trig.PRNumber != 42 || trig.Branch != "feat/auth" || trig.RepoPath != apiPath {
			t.Fatalf("unexpected trigger: %+v", trig)
		}
	})

	t.Run("GitLab MR URL", func(t *testing.T) {
		msg := "Please check https://gitlab.com/org/team/demo-service/-/merge_requests/19"
		trig, err := mezonbot.ParsePRTrigger(cfg, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if trig == nil || trig.Project != "demo-service" || trig.PRNumber != 19 || trig.RepoPath != assistPath {
			t.Fatalf("unexpected trigger: %+v", trig)
		}
	})

	t.Run("Azure DevOps PR URL", func(t *testing.T) {
		msg := "Review https://dev.azure.com/acme/DemoProject/_git/desktop-client/pullrequest/108"
		trig, err := mezonbot.ParsePRTrigger(cfg, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if trig == nil || trig.Project != "desktop-client" || trig.PRNumber != 108 || trig.RepoPath != desktopPath {
			t.Fatalf("unexpected trigger: %+v", trig)
		}
	})

	t.Run("Chat command with REPO_MAP alias", func(t *testing.T) {
		msg := "*review custom-alias 55 develop"
		trig, err := mezonbot.ParsePRTrigger(cfg, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if trig == nil || trig.Project != "custom-alias" || trig.PRNumber != 55 || trig.Branch != "develop" || trig.RepoPath != assistPath {
			t.Fatalf("unexpected trigger: %+v", trig)
		}
	})

	t.Run("Short command with CHANNEL_REPO_MAP", func(t *testing.T) {
		msg := "!review #88"
		trig, err := mezonbot.ParsePRTrigger(cfg, "ch_api", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if trig == nil || trig.Project != "backend-api" || trig.PRNumber != 88 || trig.RepoPath != apiPath {
			t.Fatalf("unexpected trigger: %+v", trig)
		}
	})
}

func TestParsePRTriggersMultipleURLs(t *testing.T) {
	baseDir := t.TempDir()
	demoPath := setupFakeGitRepo(t, baseDir, "demo-app")

	cfg := &config.Config{
		ReposBaseDir: baseDir,
		RepoMap: map[string]string{
			"demo-app": demoPath,
		},
	}

	t.Run("preserves order for 2 GitHub PRs in one message", func(t *testing.T) {
		msg := "dạ a ơi, nhờ a review giúp em 2 PR improve logs với ạ\nhttps://github.com/acme/demo-app/pull/101\nhttps://github.com/acme/demo-app/pull/102"
		triggers, err := mezonbot.ParsePRTriggers(cfg, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(triggers) != 2 {
			t.Fatalf("expected 2 triggers, got %d (%+v)", len(triggers), triggers)
		}
		if triggers[0].PRNumber != 101 || triggers[1].PRNumber != 102 {
			t.Fatalf("expected PRs [101, 102], got [%d, %d]", triggers[0].PRNumber, triggers[1].PRNumber)
		}
	})

	t.Run("preserves order and deduplicates duplicates", func(t *testing.T) {
		msg := "https://github.com/acme/demo-app/pull/103\nhttps://github.com/acme/demo-app/pull/104\nhttps://github.com/acme/demo-app/pull/103"
		triggers, err := mezonbot.ParsePRTriggers(cfg, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(triggers) != 2 || triggers[0].PRNumber != 103 || triggers[1].PRNumber != 104 {
			t.Fatalf("expected [103, 104], got %+v", triggers)
		}
	})

	t.Run("mixed GitHub and Azure DevOps URLs in one message", func(t *testing.T) {
		e2ePath := setupFakeGitRepo(t, baseDir, "demo-e2e-testing")
		cfg2 := &config.Config{
			ReposBaseDir: baseDir,
			RepoMap: map[string]string{
				"demo-app":         demoPath,
				"demo-e2e-testing": e2ePath,
			},
		}
		msg := "check https://dev.azure.com/acme/DemoProject/_git/demo-e2e-testing/pullrequest/201 and https://github.com/acme/demo-app/pull/202"
		triggers, err := mezonbot.ParsePRTriggers(cfg2, "ch_1", msg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(triggers) != 2 || triggers[0].PRNumber != 201 || triggers[1].PRNumber != 202 {
			t.Fatalf("expected [201, 202], got %+v", triggers)
		}
	})
}

func TestIsTargetMentioned(t *testing.T) {
	ownerID := "1000000000000000001"
	ownerUsername := "alex.dev"
	targetIDs := []string{ownerID, "1000000000000000002", "1000000000000000003"}

	t.Run("False positives must not match", func(t *testing.T) {
		cases := []struct {
			name string
			msg  *mezon.ChannelMessage
			text string
		}{
			{
				name: "bob PR 105",
				text: "https://github.com/acme/demo-app/pull/105\nEm nhờ anh review PR giúp em ạ",
			},
			{
				name: "bob PR 106",
				text: "https://github.com/acme/demo-app/pull/106\nEm nhờ anh review PR giúp em với ạ",
			},
			{
				name: "generic review request 1",
				text: "dạ a ơi, nhờ a review giúp em PR https://github.com/acme/demo-app/pull/107",
			},
			{
				name: "generic review request 2",
				text: "a ơi, nhờ a review giúp e với https://github.com/acme/demo-app/pull/100",
			},
			{
				name: "generic merge request",
				text: "nhờ anh merge giúp em https://github.com/acme/demo-app/pull/101",
			},
			{
				name: "generic check request",
				text: "anh check giúp em https://github.com/acme/demo-app/pull/102",
			},
			{
				name: "similar handle prefix @alex.tran",
				text: "@alex.tran nhờ review https://github.com/a/b/pull/1",
			},
			{
				name: "email containing owner handle",
				text: "liên hệ foo@alex.dev.vn xem https://github.com/a/b/pull/1",
			},
			{
				name: "partial word containing alex",
				text: "bảo alexander xem https://github.com/a/b/pull/1",
			},
			{
				name: "random chat with PR URL",
				text: "random chat message with https://github.com/a/b/pull/1",
			},
			{
				name: "mentions another user even if text casually mentions anh alex",
				msg: &mezon.ChannelMessage{
					Mentions: []mezon.Mention{
						{UserID: "999", Username: "chris.dev"},
					},
				},
				text: "@chris.dev xem giúp em giống PR anh alex hôm qua https://github.com/a/b/pull/1",
			},
			{
				name: "referenced message from another user mentioning owner in body",
				msg: &mezon.ChannelMessage{
					ReferencedMessage: json.RawMessage(`{"sender_id":"999","username":"chris.dev","content":"{\"t\":\"hỏi alex.dev nhé\"}"}`),
				},
				text: "Em gửi lại link PR https://github.com/a/b/pull/1",
			},
			{
				name: "github URL containing ownerUsername",
				text: "review giúp em https://github.com/alex.dev/demo-app/pull/123",
			},
			{
				name: "branch hint containing ownerUsername",
				text: "check PR https://github.com/org/repo/pull/123 branch: feat/alex.dev/fix",
			},
			{
				name: "email address containing ownerUsername",
				text: "gửi mail alex.dev@acme.example về https://github.com/org/repo/pull/123",
			},
			{
				name: "protobuf mention with RoleID=0 and UserID=0 targets another user",
				msg: &mezon.ChannelMessage{
					Mentions: []mezon.Mention{
						{UserID: "0", RoleID: "0", Username: "chris.dev"},
					},
				},
				text: "@chris.dev xem giúp em giống PR anh alex hôm qua https://github.com/a/b/pull/1",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				matched, reason := mezonbot.MatchTargetReason(tc.msg, tc.text, targetIDs, ownerUsername)
				if matched {
					t.Fatalf("expected false, got true (reason=%q) for %q", reason, tc.text)
				}
				if mezonbot.IsTargetMentioned(tc.msg, tc.text, targetIDs, ownerUsername) {
					t.Fatalf("IsTargetMentioned expected false for %q", tc.text)
				}
			})
		}
	})

	t.Run("Positive cases must match with expected reason", func(t *testing.T) {
		cases := []struct {
			name       string
			msg        *mezon.ChannelMessage
			text       string
			ids        []string
			owner      string
			wantReason string
		}{
			{
				name: "mention by owner user ID even with other mention",
				msg: &mezon.ChannelMessage{
					Mentions: []mezon.Mention{
						{UserID: "999", Username: "chris.dev"},
						{UserID: ownerID, Username: "alex.dev"},
					},
				},
				text:       "check PR",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "mention:user_id",
			},
			{
				name: "reply reference by owner sender ID",
				msg: &mezon.ChannelMessage{
					References: []mezon.MessageRef{
						{MessageSenderID: ownerID, MessageSenderUsername: "alex.dev"},
					},
				},
				text:       "https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "reply:sender_id",
			},
			{
				name: "reply reference by owner sender username",
				msg: &mezon.ChannelMessage{
					References: []mezon.MessageRef{
						{MessageSenderID: "other-id", MessageSenderUsername: "@alex.dev"},
					},
				},
				text:       "https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "reply:sender_name",
			},
			{
				name: "referenced message JSON with string sender_id",
				msg: &mezon.ChannelMessage{
					ReferencedMessage: json.RawMessage(`{"sender_id":"1000000000000000001","username":"alex.dev"}`),
				},
				text:       "https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "referenced_message:sender_id",
			},
			{
				name: "referenced message JSON with numeric sender_id",
				msg: &mezon.ChannelMessage{
					ReferencedMessage: json.RawMessage(`{"sender_id":1000000000000000001}`),
				},
				text:       "https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "referenced_message:sender_id",
			},
			{
				name:       "text @alex.dev",
				text:       "@alex.dev, review giúp em https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "text:@owner_username",
			},
			{
				name:       "text anh alex",
				text:       "anh alex review giúp em https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "text:vn_name:anh alex",
			},
			{
				name:       "text a alex",
				text:       "a alex check https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "text:vn_name:a alex",
			},
			{
				name:       "text @alex",
				text:       "@alex review giúp em https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "text:short_mention:@alex",
			},
			{
				name:       "text owner username with colon",
				text:       "alex.dev: review giúp em https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "text:owner_username",
			},
			{
				name: "role mention does not block explicit owner short name",
				msg: &mezon.ChannelMessage{
					Mentions: []mezon.Mention{
						{UserID: "0", RoleID: "12345", Rolename: "backend"},
					},
				},
				text:       "@backend anh alex xem giúp https://github.com/a/b/pull/1",
				ids:        targetIDs,
				owner:      ownerUsername,
				wantReason: "text:vn_name:anh alex",
			},
			{
				name:       "command *review",
				text:       "*review demo-app 105",
				ids:        nil,
				owner:      "",
				wantReason: "command:review",
			},
			{
				name:       "command *help",
				text:       "*help",
				ids:        nil,
				owner:      "",
				wantReason: "command:help",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				matched, reason := mezonbot.MatchTargetReason(tc.msg, tc.text, tc.ids, tc.owner)
				if !matched || reason != tc.wantReason {
					t.Fatalf("got (%v, %q), want (true, %q)", matched, reason, tc.wantReason)
				}
				if !mezonbot.IsTargetMentioned(tc.msg, tc.text, tc.ids, tc.owner) {
					t.Fatalf("IsTargetMentioned expected true")
				}
			})
		}
	})
}

func TestApproveAndReplyViaMezonCLI(t *testing.T) {
	tmpDir := t.TempDir()
	argsCaptureFile := filepath.Join(tmpDir, "cli_args.txt")
	fakeMezonCLI := filepath.Join(tmpDir, "fake-mezon")

	script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > " + argsCaptureFile + "\necho '{\"message_id\": 999999}'\n"
	if err := os.WriteFile(fakeMezonCLI, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		MezonCLIBin:  fakeMezonCLI,
		BlazoEnabled: false,
	}
	store := engine.NewStore(5 * time.Minute)
	wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
	dispatcher := engine.NewDispatcher(1, store, wm, nil)
	approvals := mezonbot.NewApprovalStore()
	svc := mezonbot.NewService(cfg, dispatcher, store, approvals)

	job := engine.Job{
		ID:             "pr_review-test-1",
		IdempotencyKey: "pr_review:backend-api:42",
		PipelineName:   "pr_review",
		Payload: map[string]any{
			"clan_id":    "1777888999",
			"channel_id": "1888999000",
			"message_id": "1999000111",
			"project":    "backend-api",
			"pr_number":  42,
			"branch":     "HEAD",
		},
		CreatedAt: time.Now(),
	}

	svc.NotifyJobCompleted(job, "### LGTM\n- Code sạch, test đầy đủ.", nil)

	rec, err := svc.ApproveJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("ApproveJob failed: %v", err)
	}
	if rec.Status != mezonbot.ApprovalApproved {
		t.Fatalf("expected status APPROVED, got %s", rec.Status)
	}

	rawArgs, err := os.ReadFile(argsCaptureFile)
	if err != nil {
		t.Fatalf("read captured CLI args failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawArgs)), "\n")
	// Expected: mcp call reply_to_message --args <json>
	if len(lines) != 5 || lines[0] != "mcp" || lines[1] != "call" || lines[2] != "reply_to_message" || lines[3] != "--args" {
		t.Fatalf("unexpected CLI invocation args: %v", lines)
	}

	var parsed map[string]string
	if err := json.Unmarshal([]byte(lines[4]), &parsed); err != nil {
		t.Fatalf("invalid JSON passed to --args: %v", err)
	}
	if parsed["clan_id"] != "1777888999" || parsed["channel_id"] != "1888999000" || parsed["message_id"] != "1999000111" {
		t.Fatalf("unexpected reply_to_message target: %+v", parsed)
	}
	if !strings.Contains(parsed["content"], "LGTM") {
		t.Fatalf("expected review content in reply, got: %s", parsed["content"])
	}
}

func TestApproveAndArchiveEmailNative(t *testing.T) {
	tmpDir := t.TempDir()
	mailClient := &fakeMailClient{}

	cfg := &config.Config{
		BlazoEnabled: false,
	}
	store := engine.NewStore(5 * time.Minute)
	wm := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
	dispatcher := engine.NewDispatcher(1, store, wm, nil)
	approvals := mezonbot.NewApprovalStore()
	svc := mezonbot.NewService(cfg, dispatcher, store, approvals).WithMailClient(mailClient)

	job := engine.Job{
		ID:             "email_triage-test-12",
		IdempotencyKey: "email_triage:email:12:INBOX",
		PipelineName:   "email_triage",
		Payload: map[string]any{
			"email_id":     "12:INBOX",
			"category":     "BUSINESS_LEAD",
			"priority":     "HIGH",
			"subject":      "PartnerCo x ACME Corp",
			"from_display": "Alice Tran <alice@partner.example>",
			"reply_to":     "alice@partner.example",
			"reason":       "Đối tác AI đề xuất hợp tác",
		},
		CreatedAt: time.Now(),
	}

	agentResult := "===SUMMARY===\n- Đối tác PartnerCo muốn demo công cụ AI.\n===DRAFT_REPLY===\nHi Alice,\nThank you for reaching out. Let's schedule a call next Tuesday.\nBest regards,\nAlex"
	svc.NotifyJobCompleted(job, agentResult, nil)

	// 1. Test Approve (native SMTP send)
	rec, err := svc.ApproveJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("ApproveJob for email_triage failed: %v", err)
	}
	if rec.Status != mezonbot.ApprovalApproved {
		t.Fatalf("expected status APPROVED, got %s", rec.Status)
	}
	if len(mailClient.sends) != 1 || mailClient.sends[0].To != "alice@partner.example" || mailClient.sends[0].Subject != "Re: PartnerCo x ACME Corp" {
		t.Fatalf("unexpected native SMTP send call: %+v", mailClient.sends)
	}
	if !strings.Contains(mailClient.sends[0].Body, "Hi Alice,") || strings.Contains(mailClient.sends[0].Body, "===SUMMARY===") {
		t.Fatalf("expected clean draft reply body, got:\n%s", mailClient.sends[0].Body)
	}

	// 2. Test Archive (native IMAP archive)
	recArch, err := svc.ArchiveJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("ArchiveJob failed: %v", err)
	}
	if recArch.Status != mezonbot.ApprovalArchived {
		t.Fatalf("expected status ARCHIVED, got %s", recArch.Status)
	}
	if len(mailClient.moves) != 1 || mailClient.moves[0].ID != "12:INBOX" || mailClient.moves[0].Folder != "Archive" {
		t.Fatalf("unexpected native archive move call: %+v", mailClient.moves)
	}
}

func TestReviewGuidanceAndRepositoryErrors(t *testing.T) {
	for _, text := range []string{"*review", "/review", "!review project", "*review #0"} {
		if !mezonbot.IsTargetMentioned(nil, text, nil, "") {
			t.Errorf("explicit command not targeted: %q", text)
		}
		trigger, err := mezonbot.ParsePRTrigger(nil, "channel", text)
		if trigger != nil || err == nil || !strings.Contains(err.Error(), "incomplete review command") {
			t.Errorf("missing command guidance for %q: %+v, %v", text, trigger, err)
		}
	}
	for _, text := range []string{"*help", "!HELP", "/help"} {
		if !mezonbot.IsTargetMentioned(nil, text, nil, "") {
			t.Errorf("help command not targeted: %q", text)
		}
	}
	for _, text := range []string{"ordinary chat", "please review this sometime", "*reviewer"} {
		trigger, err := mezonbot.ParsePRTrigger(nil, "channel", text)
		if trigger != nil || err != nil {
			t.Errorf("ordinary chat should stay quiet: %q: %+v, %v", text, trigger, err)
		}
	}
	base := t.TempDir()
	repo := setupFakeGitRepo(t, base, "demo-app")
	cfg := &config.Config{
		RepoMap:        map[string]string{"demo-app": repo},
		ChannelRepoMap: map[string]string{"channel": repo},
	}
	for _, config := range []*config.Config{nil, cfg} {
		trigger, err := mezonbot.ParsePRTrigger(config, "channel", "*review missing-project 42")
		if trigger != nil || err == nil || !strings.Contains(err.Error(), "missing-project") {
			t.Errorf("wrong repository selected instead of targeted error: %+v, %v", trigger, err)
		}
	}
}

func TestEmailTriageClassifyOnlyThenDraftOnDemand(t *testing.T) {
	tmpDir := t.TempDir()
	agentMarker := filepath.Join(tmpDir, "agent_spawned.txt")
	fakeAgent := filepath.Join(tmpDir, "fake_agent.sh")
	script := "#!/usr/bin/env bash\necho 'spawned' > " + agentMarker + "\ncat <<'EOF'\n===SUMMARY===\n- Tóm tắt bởi Agent\n===DRAFT_REPLY===\nHi Alice,\nLet's meet tomorrow.\nBest,\nAlex\nEOF\n"
	if err := os.WriteFile(fakeAgent, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		AgentBinary:  fakeAgent,
		BlazoEnabled: false,
	}
	pipe := pipelines.NewEmailTriagePipeline(cfg)

	// 1. Initial email triage (generate_draft is not set) -> MUST NOT spawn agent, draft must be empty.
	initialPayload := map[string]any{
		"job_id":       "email_triage-init-1",
		"email_id":     "88:INBOX",
		"category":     "BUSINESS_LEAD",
		"priority":     "HIGH",
		"subject":      "Partnership Inquiry",
		"from_display": "Alice <alice@example.com>",
		"reply_to":     "alice@example.com",
		"reason":       "Khách hàng tiềm năng liên hệ hợp tác",
		"email_body":   "Hello Alex, we would like to partner with your team.",
	}
	out1, err := pipe.Execute(context.Background(), initialPayload)
	if err != nil {
		t.Fatalf("initial Execute failed: %v", err)
	}
	if _, statErr := os.Stat(agentMarker); statErr == nil {
		t.Fatalf("expected coding agent NOT to be spawned during initial classification-only triage")
	}

	sum1, draft1 := mezonbot.ParseEmailTriageOutput(out1)
	if sum1 == "" || !strings.Contains(sum1, "Khách hàng tiềm năng liên hệ hợp tác") {
		t.Fatalf("expected summary from API reason, got: %q", sum1)
	}
	if draft1 != "" {
		t.Fatalf("expected empty draft reply on initial triage, got: %q", draft1)
	}

	rec1 := mezonbot.NewApprovalRecordFromJob(engine.Job{
		ID:             "email_triage-init-1",
		IdempotencyKey: "email_triage:email:88:INBOX",
		PipelineName:   "email_triage",
		Payload:        initialPayload,
	}, out1, nil)
	card1 := mezonbot.BuildApprovalMessageContent(rec1, "")
	if len(card1.Components) != 1 {
		t.Fatalf("expected 1 action row on card1")
	}
	hasCreateDraftBtn := false
	for _, btn := range card1.Components[0].Components {
		if strings.HasPrefix(btn.ID, mezonbot.ButtonPrefixApprove) {
			t.Fatalf("Approve & Send button must not be shown when draft is empty")
		}
		if strings.HasPrefix(btn.ID, mezonbot.ButtonPrefixRework) && btn.Component.Label == "✍️ Tạo Draft Reply" {
			hasCreateDraftBtn = true
		}
	}
	if !hasCreateDraftBtn {
		t.Fatalf("expected '✍️ Tạo Draft Reply' button on initial email card")
	}

	// 2. User clicks '✍️ Tạo Draft Reply' (generate_draft = true) -> MUST spawn agent and produce Draft Reply.
	draftPayload := map[string]any{
		"job_id":         "email_triage-draft-2",
		"email_id":       "88:INBOX",
		"category":       "BUSINESS_LEAD",
		"priority":       "HIGH",
		"subject":        "Partnership Inquiry",
		"from_display":   "Alice <alice@example.com>",
		"reply_to":       "alice@example.com",
		"reason":         "Khách hàng tiềm năng liên hệ hợp tác",
		"email_body":     "Hello Alex, we would like to partner with your team.",
		"generate_draft": true,
	}
	out2, err := pipe.Execute(context.Background(), draftPayload)
	if err != nil {
		t.Fatalf("on-demand draft Execute failed: %v", err)
	}
	if _, statErr := os.Stat(agentMarker); statErr != nil {
		t.Fatalf("expected coding agent to be spawned when generate_draft=true")
	}
	_, draft2 := mezonbot.ParseEmailTriageOutput(out2)
	if !strings.Contains(draft2, "Let's meet tomorrow.") {
		t.Fatalf("expected agent draft reply, got: %q", draft2)
	}
}

func TestEmailEventFYIAndMarkSpamJob(t *testing.T) {
	tmpDir := t.TempDir()
	mailClient := &fakeMailClient{}

	cfg := &config.Config{
		EmailRulesFile: filepath.Join(tmpDir, "email-rules.json"),
		EmailCacheFile: filepath.Join(tmpDir, "classifier-cache.json"),
		BlazoEnabled:   false,
	}
	pipe := pipelines.NewEmailTriagePipeline(cfg).WithMailClient(mailClient)

	eventPayload := map[string]any{
		"job_id":       "email_triage-event-1",
		"email_id":     "1001:42",
		"category":     "EVENT_NOTICE",
		"priority":     "MEDIUM",
		"subject":      "Thư mời hội nghị Tech Summit",
		"from_display": "Tech Summit <contact@events-assoc.example.org>",
		"reply_to":     "contact@events-assoc.example.org",
		"reason":       "Thông báo sự kiện hội nghị",
		"email_body":   "Kính mời Quý doanh nghiệp tham dự...",
	}
	out, err := pipe.Execute(context.Background(), eventPayload)
	if err != nil {
		t.Fatalf("Event FYI Execute failed: %v", err)
	}
	if !strings.Contains(out, "không cần phản hồi") {
		t.Fatalf("expected FYI message for EVENT_NOTICE, got: %q", out)
	}

	rec := mezonbot.NewApprovalRecordFromJob(engine.Job{
		ID:             "email_triage-event-1",
		IdempotencyKey: "email_triage:email:1001:42",
		PipelineName:   "email_triage",
		Payload:        eventPayload,
	}, out, nil)

	card := mezonbot.BuildApprovalMessageContent(rec, "")
	if len(card.Embed) == 0 || !strings.Contains(card.Embed[0].Title, "📢 [FYI]") {
		t.Fatalf("expected FYI title badge, got: %+v", card.Embed)
	}
	hasSpamBtn := false
	for _, btn := range card.Components[0].Components {
		if strings.HasPrefix(btn.ID, mezonbot.ButtonPrefixRework) {
			t.Fatalf("EVENT_NOTICE FYI card should not show Tạo Draft Reply button")
		}
		if strings.HasPrefix(btn.ID, mezonbot.ButtonPrefixSpam) {
			hasSpamBtn = true
		}
	}
	if !hasSpamBtn {
		t.Fatalf("expected Mark Spam button on email card")
	}

	approvals := mezonbot.NewApprovalStore()
	approvals.Save(rec)
	svc := mezonbot.NewService(cfg, nil, engine.NewStore(time.Minute), approvals).WithMailClient(mailClient)

	updated, err := svc.MarkSpamJob(context.Background(), rec.JobID)
	if err != nil {
		t.Fatalf("MarkSpamJob failed: %v", err)
	}
	if updated.Status != mezonbot.ApprovalSpam {
		t.Fatalf("expected status SPAM, got %s", updated.Status)
	}
	if len(mailClient.moves) != 1 || mailClient.moves[0].ID != "1001:42" || mailClient.moves[0].Folder != "Spam" || mailClient.moves[0].Label != "AI_Spam" {
		t.Fatalf("unexpected native mark-spam move: %+v", mailClient.moves)
	}
	rules := email.LoadRules(cfg.EmailRulesFile)
	if len(rules.BlockedSenders) != 1 || rules.BlockedSenders[0] != "contact@events-assoc.example.org" {
		t.Fatalf("expected sender added to blocked_senders, got: %+v", rules.BlockedSenders)
	}
}

