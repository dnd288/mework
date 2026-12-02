package ingress

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mework/internal/config"
	"mework/internal/engine"
	"mework/internal/mezonbot"
	"mework/internal/slackwatch"
)

func TestSlackSyncConfigAndApprovalReply(t *testing.T) {
	var mu sync.Mutex
	var posted []map[string]any

	mockSlack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "team": "Acme", "user": "bot", "user_id": "UBOT", "url": "https://acme.slack.com",
			})
		case "/conversations.info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "channel": map[string]any{"id": "C999", "name": "general"},
			})
		case "/users.info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "user": map[string]any{"id": "U1", "name": "bob"},
			})
		case "/conversations.history":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"messages": []map[string]any{
					{"type": "message", "user": "U1", "text": "Ai check giup kenh Slack nay voi", "ts": "1700001000.000100"},
				},
			})
		case "/chat.postMessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			posted = append(posted, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "1700001001.000200"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSlack.Close()

	tmpDir := t.TempDir()
	cfg := &config.Config{
		HTTPPort:               "0",
		BlazoEnabled:           false,
		SettingsFile:           filepath.Join(tmpDir, "settings.json"),
		SlackAPIBaseURL:        mockSlack.URL,
		SlackPollInterval:      30 * time.Second,
		SlackIgnoreBotMessages: true,
		SlackSeenFile:          filepath.Join(tmpDir, "slack-seen.json"),
	}
	store := engine.NewStore(10 * time.Minute)
	disp := engine.NewDispatcher(1, store, engine.NewWorktreeManager(filepath.Join(tmpDir, "wt")), nil)
	approvals := mezonbot.NewApprovalStore()
	var ms *mezonbot.Service
	slackIng := slackwatch.NewIngestor(cfg, func(msg slackwatch.IncomingMessage) {
		if ms != nil {
			ms.NotifySlackMessage(msg)
		}
	})
	ms = mezonbot.NewService(cfg, disp, store, approvals).WithSlackIngestor(slackIng)
	srv := NewServer(disp, store).WithMezonService(cfg, ms).WithSlackIngestor(slackIng)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Save Slack config via PUT /api/v1/dashboard/config and verify token masking
	rs := cfg.ExportRuntimeSettings()
	if rs.Plugins == nil {
		rs.Plugins = make(map[string]map[string]any)
	}
	rs.Plugins["slack_watcher"] = map[string]any{
		"slack_enabled":     true,
		"slack_token":       "xoxb-real-secret-token",
		"slack_channel_ids": "C999",
	}
	bodyBytes, _ := json.Marshal(rs)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/dashboard/config", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT config: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT config status = %d", resp.StatusCode)
	}
	var cfgResp struct {
		Config config.RuntimeSettings `json:"config"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&cfgResp)
	slackTok, _ := cfgResp.Config.Plugins["slack_watcher"]["slack_token"].(string)
	if slackTok == "xoxb-real-secret-token" || slackTok == "" {
		t.Fatalf("expected masked slack_token, got %q", slackTok)
	}

	// 2. Trigger POST /api/v1/slack/sync
	syncResp, err := http.Post(ts.URL+"/api/v1/slack/sync", "application/json", bytes.NewBufferString(`{"limit":20,"baseline_if_empty":false}`))
	if err != nil {
		t.Fatalf("POST /api/v1/slack/sync: %v", err)
	}
	defer syncResp.Body.Close()
	if syncResp.StatusCode != http.StatusOK {
		t.Fatalf("slack sync status = %d", syncResp.StatusCode)
	}

	// 3. Verify approval record was created and dashboard state includes ingestors.slack_watcher
	stateResp, err := http.Get(ts.URL + "/api/v1/dashboard/state")
	if err != nil {
		t.Fatalf("GET state: %v", err)
	}
	defer stateResp.Body.Close()
	var state struct {
		Ingestors map[string]any `json:"ingestors"`
		Approvals []struct {
			JobID        string `json:"job_id"`
			PipelineName string `json:"pipeline_name"`
			Status       string `json:"status"`
		} `json:"approvals"`
	}
	_ = json.NewDecoder(stateResp.Body).Decode(&state)
	if _, ok := state.Ingestors["slack_watcher"]; !ok {
		t.Fatal("expected ingestors.slack_watcher in dashboard state")
	}
	if len(state.Approvals) != 1 || state.Approvals[0].PipelineName != "slack_message" {
		t.Fatalf("expected 1 slack_message approval, got %+v", state.Approvals)
	}
	jobID := state.Approvals[0].JobID

	// 4. Save draft reply & approve it -> posts thread reply to Slack
	draftReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/approvals/"+jobID+"/draft", bytes.NewBufferString(`{"draft":"Minh dang check roi nhe!"}`))
	draftReq.Header.Set("Content-Type", "application/json")
	draftResp, err := http.DefaultClient.Do(draftReq)
	if err != nil {
		t.Fatalf("PUT draft: %v", err)
	}
	draftResp.Body.Close()
	if draftResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT draft status = %d", draftResp.StatusCode)
	}

	approveResp, err := http.Post(ts.URL+"/api/v1/approvals/"+jobID+"/approve", "application/json", nil)
	if err != nil {
		t.Fatalf("POST approve: %v", err)
	}
	approveResp.Body.Close()
	if approveResp.StatusCode != http.StatusOK {
		t.Fatalf("POST approve status = %d", approveResp.StatusCode)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(posted) != 1 || posted[0]["channel"] != "C999" || posted[0]["thread_ts"] != "1700001000.000100" || posted[0]["text"] != "Minh dang check roi nhe!" {
		t.Fatalf("unexpected Slack posted reply: %+v", posted)
	}
}
