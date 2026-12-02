package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"mework/internal/config"
	"mework/internal/email"
	"mework/internal/engine"
	"mework/internal/ingress"
	"mework/internal/mezonbot"
)

type smokeMailClient struct {
	dir string
}

func (c *smokeMailClient) AccountID() string          { return "smoke:test" }
func (c *smokeMailClient) AccountInfo() email.AccountConfig { return email.AccountConfig{AccountID: "smoke:test"} }
func (c *smokeMailClient) EnsureStandardFolders(context.Context) ([]string, error) { return nil, nil }
func (c *smokeMailClient) LoadMessages(context.Context, string, int, int) ([]email.EmailMessage, error) {
	return nil, nil
}
func (c *smokeMailClient) ReadMessage(context.Context, string) (string, string, error) {
	return "smoke", "smoke body", nil
}
func (c *smokeMailClient) ApplyLabels(context.Context, map[string]string) (map[string]int, error) {
	return nil, nil
}
func (c *smokeMailClient) ModifyMessages(context.Context, []string, []string, []string) error { return nil }
func (c *smokeMailClient) MoveMessage(context.Context, string, string, string) error         { return nil }
func (c *smokeMailClient) SendEmail(_ context.Context, _, _, _ string) error {
	f, err := os.OpenFile(filepath.Join(c.dir, "sends"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err == nil {
		_, _ = f.WriteString("send\n")
		_ = f.Close()
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(filepath.Join(c.dir, "fail")); err == nil {
		return fmt.Errorf("deliberate send failure")
	}
	return nil
}

func main() {
	dir := os.Getenv("UX_SMOKE_DIR")
	if dir == "" {
		panic("UX_SMOKE_DIR required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		panic(err)
	}
	cli := filepath.Join(dir, "send.sh")
	script := "#!/bin/sh\nprintf 'send\\n' >> \"$UX_SMOKE_DIR/sends\"\nsleep 2\nif test -f \"$UX_SMOKE_DIR/fail\"; then echo 'deliberate send failure' >&2; exit 1; fi\nprintf '{\"message_id\":\"smoke-message\"}\\n'\n"
	if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
		panic(err)
	}
	cfg := &config.Config{HTTPPort: "18084", AgentBinary: "claude", AgentTimeout: time.Minute, SettingsFile: filepath.Join(dir, "settings.json"), MezonCLIBin: cli, PRReplyTemplate: "{{result}}"}
	store := engine.NewStore(time.Minute)
	disp := engine.NewDispatcher(1, store, engine.NewWorktreeManager(filepath.Join(dir, "wt")), nil)
	approvals := mezonbot.NewApprovalStore()
	seed := func() {
		for i := range 24 {
			id := fmt.Sprintf("review-%02d", i)
			status := mezonbot.ApprovalPending
			if i >= 18 {
				status = mezonbot.ApprovalApproved
			}
			approvals.Save(&mezonbot.ApprovalRecord{JobID: id, IdempotencyKey: id, PipelineName: "pr_review", Status: status, Project: "demo", PRNumber: 100 + i, PRURL: fmt.Sprintf("https://github.com/example/demo/pull/%d", 100+i), ChannelID: "123", ChannelLabel: "engineering", MessageID: "456", SenderName: "reviewer", Result: "PR review: check the boundary before merging.\n\n```go\nif count < 0 { return err }\n```", Payload: map[string]any{"project": "demo", "pr_number": 100 + i}, CreatedAt: time.Now().Add(-time.Duration(i) * time.Minute), UpdatedAt: time.Now()})
		}
		approvals.Save(&mezonbot.ApprovalRecord{JobID: "mail-urgent", IdempotencyKey: "mail-urgent", PipelineName: "email_triage", Status: mezonbot.ApprovalPending, EmailID: "mail-urgent", EmailSubject: "Production incident follow-up", EmailReplyTo: "client@example.invalid", EmailFrom: "Client", EmailSummary: "Confirm mitigation status.", EmailDraftReply: "We have applied the mitigation.", Payload: map[string]any{"email_id": "mail-urgent"}, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	}
	seed()
	ms := mezonbot.NewService(cfg, disp, store, approvals).WithMailClient(&smokeMailClient{dir: dir})
	srv := ingress.NewServer(disp, store).WithMezonService(cfg, ms)
	mux := http.NewServeMux()
	mux.Handle("/", srv.Handler())
	mux.HandleFunc("POST /smoke/reset", func(w http.ResponseWriter, r *http.Request) {
		seed()
		for _, rec := range approvals.List() {
			approvals.Update(rec.JobID, func(r *mezonbot.ApprovalRecord) {
				r.Status = mezonbot.ApprovalPending
				r.Error = ""
				r.ReplyOutput = ""
			})
		}
		_ = os.Remove(filepath.Join(dir, "sends"))
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /smoke/update", func(w http.ResponseWriter, r *http.Request) {
		approvals.Update("review-01", func(rec *mezonbot.ApprovalRecord) { rec.Result = "Updated remotely" })
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /smoke/sends", func(w http.ResponseWriter, r *http.Request) {
		b, _ := os.ReadFile(filepath.Join(dir, "sends"))
		_ = json.NewEncoder(w).Encode(string(b))
	})
	if err := http.ListenAndServe("127.0.0.1:18084", mux); err != nil {
		panic(err)
	}
}
