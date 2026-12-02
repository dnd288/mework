package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mework/internal/config"
	"mework/internal/core"
	"mework/internal/email"
	"mework/internal/engine"
	"mework/internal/mezonbot"
)

func TestDashboardRoutesAndConfigUpdate(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Load()
	cfg.BlazoEnabled = false
	cfg.SettingsFile = filepath.Join(tmpDir, "workflow-settings.json")
	cfg.EmailSeenFile = filepath.Join(tmpDir, "seen.json")

	store := engine.NewStore(10 * time.Minute)
	wt := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
	approvals := mezonbot.NewApprovalStore()
	disp := engine.NewDispatcher(1, store, wt, nil)
	ing := email.NewIngestor(cfg, disp, store)
	ms := mezonbot.NewService(cfg, disp, store, approvals).WithEmailIngestor(ing)

	// Seed a pending email approval record
	approvals.Save(&mezonbot.ApprovalRecord{
		JobID:           "email_triage-test-1",
		IdempotencyKey:  "email_triage:email:E1",
		PipelineName:    "email_triage",
		Status:          mezonbot.ApprovalPending,
		EmailID:         "E1",
		EmailCategory:   "URGENT_CLIENT_WORK",
		EmailSubject:    "Need production hotfix",
		EmailFrom:       "Client <client@acme.io>",
		EmailReplyTo:    "client@acme.io",
		EmailSummary:    "- Khách cần hotfix",
		EmailDraftReply: "Hi Client, we are checking right now.",
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})

	srv := NewServer(disp, store).WithMezonService(cfg, ms).WithEmailIngestor(ing)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. GET / should return embedded n8n Workflow Studio HTML
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("expected text/html content-type, got %q", ct)
	}

	// 2. GET /api/v1/dashboard/state should return config, approvals, email_status
	stateResp, err := http.Get(ts.URL + "/api/v1/dashboard/state")
	if err != nil {
		t.Fatalf("GET /api/v1/dashboard/state: %v", err)
	}
	defer stateResp.Body.Close()
	var stateBody struct {
		Status    string                     `json:"status"`
		Config    config.RuntimeSettings     `json:"config"`
		Approvals []*mezonbot.ApprovalRecord `json:"approvals"`
	}
	if err := json.NewDecoder(stateResp.Body).Decode(&stateBody); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if stateBody.Status != "ok" || len(stateBody.Approvals) != 1 {
		t.Fatalf("unexpected state body: %+v", stateBody)
	}

	// 3. PUT /api/v1/dashboard/config should update runtime config and persist to workflow-settings.json
	updatedSettings := stateBody.Config
	updatedSettings.AgentBinary = "pi"
	if updatedSettings.Plugins == nil {
		updatedSettings.Plugins = make(map[string]map[string]any)
	}
	if updatedSettings.Plugins["pr_review"] == nil {
		updatedSettings.Plugins["pr_review"] = make(map[string]any)
	}
	updatedSettings.Plugins["pr_review"]["pr_review_prompt"] = "Custom PR Prompt for {{pr_number}}"
	payloadBytes, _ := json.Marshal(updatedSettings)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/dashboard/config", bytes.NewReader(payloadBytes))
	req.Header.Set("Content-Type", "application/json")
	cfgResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/v1/dashboard/config: %v", err)
	}
	defer cfgResp.Body.Close()
	if cfgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from config update, got %d", cfgResp.StatusCode)
	}
	if cfg.AgentBinary != "pi" || cfg.PRReviewPrompt != "Custom PR Prompt for {{pr_number}}" {
		t.Fatalf("config was not updated in memory: bin=%q prompt=%q", cfg.AgentBinary, cfg.PRReviewPrompt)
	}

	// 4. PUT /api/v1/approvals/{job_id}/draft should update EmailDraftReply
	draftReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/approvals/email_triage-test-1/draft",
		bytes.NewReader([]byte(`{"draft":"Updated draft reply from dashboard"}`)))
	draftReq.Header.Set("Content-Type", "application/json")
	draftResp, err := http.DefaultClient.Do(draftReq)
	if err != nil {
		t.Fatalf("PUT draft: %v", err)
	}
	defer draftResp.Body.Close()
	if draftResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from draft update, got %d", draftResp.StatusCode)
	}
	rec, _ := approvals.Get("email_triage-test-1")
	if rec.EmailDraftReply != "Updated draft reply from dashboard" {
		t.Fatalf("expected updated draft reply, got %q", rec.EmailDraftReply)
	}

	// 5. GET /api/v1/version & /api/v1/catalog should expose CoreVersion and PluginAPIVersion
	verResp, err := http.Get(ts.URL + "/api/v1/version")
	if err != nil {
		t.Fatalf("GET /api/v1/version: %v", err)
	}
	defer verResp.Body.Close()
	if verResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/version status = %d", verResp.StatusCode)
	}
	var verBody struct {
		Status           string `json:"status"`
		CoreVersion      string `json:"core_version"`
		PluginAPIVersion string `json:"plugin_api_version"`
	}
	if err := json.NewDecoder(verResp.Body).Decode(&verBody); err != nil {
		t.Fatalf("decode version: %v", err)
	}
	if verBody.Status != "ok" || verBody.CoreVersion == "" || verBody.PluginAPIVersion != "v1" {
		t.Fatalf("unexpected /api/v1/version body: %+v", verBody)
	}

	catResp, err := http.Get(ts.URL + "/api/v1/catalog")
	if err != nil {
		t.Fatalf("GET /api/v1/catalog: %v", err)
	}
	defer catResp.Body.Close()
	var catBody struct {
		Status           string `json:"status"`
		CoreVersion      string `json:"core_version"`
		PluginAPIVersion string `json:"plugin_api_version"`
		Connectors       []any  `json:"connectors"`
	}
	if err := json.NewDecoder(catResp.Body).Decode(&catBody); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if catBody.Status != "ok" || catBody.CoreVersion != verBody.CoreVersion || catBody.PluginAPIVersion != "v1" || len(catBody.Connectors) == 0 {
		t.Fatalf("unexpected /api/v1/catalog body: %+v", catBody)
	}
}

func TestGenericPluginCommandsAndApprovalActions(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := &config.Config{SettingsFile: filepath.Join(tmpDir, "settings.json")}
	store := engine.NewStore(time.Minute)
	wt := engine.NewWorktreeManager(filepath.Join(tmpDir, "wt"))
	disp := engine.NewDispatcher(1, store, wt, nil)
	approvals := mezonbot.NewApprovalStore()
	approvals.Save(&mezonbot.ApprovalRecord{
		JobID:        "custom-1",
		PipelineName: "custom_pipe",
		Status:       mezonbot.ApprovalPending,
		Payload:      map[string]any{"title": "Custom Approval"},
	})
	ms := mezonbot.NewService(cfg, disp, store, approvals)
	ms.RegisterApprovalAction("custom_approve", func(_ context.Context, jobID string) (*mezonbot.ApprovalRecord, error) {
		updated, _ := approvals.Update(jobID, func(r *mezonbot.ApprovalRecord) {
			r.Status = mezonbot.ApprovalApproved
		})
		return updated, nil
	})

	reg := core.NewRegistry()
	for _, m := range core.CoreManifests() {
		_ = reg.RegisterManifest(m)
	}
	reg.RegisterCommand("custom_plugin", func(_ context.Context, cmd string, params map[string]any) (any, error) {
		return map[string]any{"echo": cmd, "params": params}, nil
	})

	srv := NewServer(disp, store).WithMezonService(cfg, ms).WithRegistry(reg)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unregistered approval action -> 404
	resp404, err := http.Post(ts.URL+"/api/v1/approvals/custom-1/actions/nonexistent", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp404.Body.Close()
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown action, got %d", resp404.StatusCode)
	}

	// Custom registered approval action -> 200 and updated status
	respOK, err := http.Post(ts.URL+"/api/v1/approvals/custom-1/actions/custom_approve", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for custom action, got %d", respOK.StatusCode)
	}
	rec, _ := approvals.Get("custom-1")
	if rec.Status != mezonbot.ApprovalApproved {
		t.Fatalf("expected APPROVED after custom action, got %s", rec.Status)
	}

	// Plugin command dispatch -> 200
	cmdResp, err := http.Post(ts.URL+"/api/v1/plugins/custom_plugin/commands/ping", "application/json", bytes.NewBufferString(`{"k":"v"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer cmdResp.Body.Close()
	if cmdResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for plugin command, got %d", cmdResp.StatusCode)
	}
	var cmdBody struct {
		Status string         `json:"status"`
		Result map[string]any `json:"result"`
	}
	_ = json.NewDecoder(cmdResp.Body).Decode(&cmdBody)
	if cmdBody.Status != "ok" || cmdBody.Result["echo"] != "ping" {
		t.Fatalf("unexpected plugin command response: %+v", cmdBody)
	}
}
