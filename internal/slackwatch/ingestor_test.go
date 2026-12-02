package slackwatch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mework/internal/config"
)

type mockSlackServer struct {
	mu           sync.Mutex
	historyByCh  map[string][]slackMessage
	postedBodies []map[string]any
	postErr      string
}

func (m *mockSlackServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth.test", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer xoxb-test-token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"team":    "Acme Workspace",
			"user":    "assistant-bot",
			"user_id": "UBOT999",
			"url":     "https://acme.slack.com",
		})
	})
	mux.HandleFunc("/conversations.info", func(w http.ResponseWriter, r *http.Request) {
		ch := r.URL.Query().Get("channel")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":      true,
			"channel": map[string]any{"id": ch, "name": "eng-alerts"},
		})
	})
	mux.HandleFunc("/users.info", func(w http.ResponseWriter, r *http.Request) {
		uid := r.URL.Query().Get("user")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"user": map[string]any{
				"id":        uid,
				"name":      "alice",
				"real_name": "Alice Nguyen",
				"profile":   map[string]any{"display_name": "alice.nguyen"},
			},
		})
	})
	mux.HandleFunc("/conversations.history", func(w http.ResponseWriter, r *http.Request) {
		ch := r.URL.Query().Get("channel")
		oldest := r.URL.Query().Get("oldest")
		m.mu.Lock()
		all := append([]slackMessage(nil), m.historyByCh[ch]...)
		m.mu.Unlock()

		var filtered []slackMessage
		for _, msg := range all {
			if oldest == "" || compareSlackTS(msg.TS, oldest) > 0 {
				filtered = append(filtered, msg)
			}
		}
		// Slack returns newest first
		for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
			filtered[i], filtered[j] = filtered[j], filtered[i]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"messages": filtered,
		})
	})
	mux.HandleFunc("/chat.postMessage", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		postErr := m.postErr
		m.postedBodies = append(m.postedBodies, body)
		m.mu.Unlock()
		if postErr != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": postErr})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "ts": "1700000999.000100"})
	})
	return mux
}

func TestSlackIngestorBaselinePollFilterAndDedup(t *testing.T) {
	mock := &mockSlackServer{
		historyByCh: map[string][]slackMessage{
			"C123": {
				{Type: "message", User: "U111", Text: "Old historical message", TS: "1700000001.000100"},
			},
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	seenPath := filepath.Join(t.TempDir(), "slack-seen.json")
	cfg := &config.Config{
		SlackEnabled:           true,
		SlackToken:             "xoxb-test-token",
		SlackAPIBaseURL:        srv.URL,
		SlackChannelIDs:        []string{"C123"},
		SlackPollInterval:      30 * time.Second,
		SlackIgnoreBotMessages: true,
		SlackSeenFile:          seenPath,
	}

	var received []IncomingMessage
	ing := NewIngestor(cfg, func(msg IncomingMessage) {
		received = append(received, msg)
	})

	// 1. Baseline sync records 1700000001.000100 without emitting old history.
	res, err := ing.SyncNow(context.Background(), 20, true)
	if err != nil {
		t.Fatalf("baseline SyncNow error: %v", err)
	}
	if res.MessagesMatched != 0 || len(received) != 0 {
		t.Fatalf("expected 0 messages on baseline, got matched=%d received=%d", res.MessagesMatched, len(received))
	}

	// 2. Add new messages: one bot message (ignored), one self message (ignored), one channel_join (ignored), and one real user message.
	mock.mu.Lock()
	mock.historyByCh["C123"] = append(mock.historyByCh["C123"],
		slackMessage{Type: "message", Subtype: "channel_join", User: "U111", Text: "joined", TS: "1700000002.000100"},
		slackMessage{Type: "message", BotID: "B777", Text: "Deploy succeeded", TS: "1700000003.000100"},
		slackMessage{Type: "message", User: "UBOT999", Text: "My own message", TS: "1700000004.000100"},
		slackMessage{Type: "message", User: "U111", Text: "Cần hỗ trợ check PR gấp", TS: "1700000005.000200"},
	)
	mock.mu.Unlock()

	res, err = ing.SyncNow(context.Background(), 20, true)
	if err != nil {
		t.Fatalf("second SyncNow error: %v", err)
	}
	if res.MessagesMatched != 1 || len(received) != 1 {
		t.Fatalf("expected 1 matched message, got matched=%d received=%d", res.MessagesMatched, len(received))
	}
	got := received[0]
	if got.ChannelName != "eng-alerts" || got.SenderName != "alice.nguyen" || got.MessageTS != "1700000005.000200" {
		t.Fatalf("unexpected incoming message: %+v", got)
	}
	if got.Permalink != "https://acme.slack.com/archives/C123/p1700000005000200" {
		t.Fatalf("unexpected permalink: %q", got.Permalink)
	}

	// 3. Reloading ingestor from persisted seenFile does not re-emit seen messages.
	received = nil
	ing2 := NewIngestor(cfg, func(msg IncomingMessage) {
		received = append(received, msg)
	})
	res, err = ing2.SyncNow(context.Background(), 20, true)
	if err != nil {
		t.Fatalf("reloaded SyncNow error: %v", err)
	}
	if res.MessagesMatched != 0 || len(received) != 0 {
		t.Fatalf("expected 0 messages after reload, got matched=%d", res.MessagesMatched)
	}
}

func TestSlackRequireMentionAndKeywords(t *testing.T) {
	mock := &mockSlackServer{
		historyByCh: map[string][]slackMessage{
			"C123": {
				{Type: "message", User: "U111", Text: "Hello everyone", TS: "1700000010.000100"},
				{Type: "message", User: "U111", Text: "Hey <@UOWNER> please check", TS: "1700000011.000100"},
				{Type: "message", User: "U111", Text: "Production deploy failed!", TS: "1700000012.000100"},
			},
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	cfg := &config.Config{
		SlackEnabled:           true,
		SlackToken:             "xoxb-test-token",
		SlackAPIBaseURL:        srv.URL,
		SlackChannelIDs:        []string{"C123"},
		SlackRequireMention:    true,
		SlackWatchUserID:       "UOWNER",
		SlackKeywords:          []string{"deploy failed"},
		SlackIgnoreBotMessages: true,
		SlackSeenFile:          filepath.Join(t.TempDir(), "seen.json"),
	}

	var matched []string
	ing := NewIngestor(cfg, func(msg IncomingMessage) {
		matched = append(matched, msg.Text)
	})

	res, err := ing.SyncNow(context.Background(), 20, false)
	if err != nil {
		t.Fatalf("SyncNow error: %v", err)
	}
	if res.MessagesMatched != 2 || len(matched) != 2 {
		t.Fatalf("expected 2 matched messages, got %d (%v)", res.MessagesMatched, matched)
	}
}

func TestPostThreadReply(t *testing.T) {
	mock := &mockSlackServer{}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	out, err := PostThreadReply(context.Background(), srv.URL, "xoxb-test-token", "C123", "1700000005.000200", "Đã tiếp nhận!")
	if err != nil {
		t.Fatalf("PostThreadReply error: %v", err)
	}
	if !strings.Contains(out, "C123") {
		t.Fatalf("unexpected output: %q", out)
	}
	mock.mu.Lock()
	if len(mock.postedBodies) != 1 || mock.postedBodies[0]["thread_ts"] != "1700000005.000200" {
		t.Fatalf("unexpected posted body: %+v", mock.postedBodies)
	}
	mock.postErr = "channel_not_found"
	mock.mu.Unlock()

	if _, err := PostThreadReply(context.Background(), srv.URL, "xoxb-test-token", "C123", "1700000005.000200", "retry"); err == nil {
		t.Fatal("expected error when Slack returns ok:false")
	}
}
