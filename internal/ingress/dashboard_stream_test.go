package ingress

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mework/internal/config"
	"mework/internal/engine"
	"mework/internal/mezonbot"
)

func receiveDashboardEvent(t *testing.T, events <-chan []byte) map[string]json.RawMessage {
	t.Helper()
	select {
	case data := <-events:
		var state map[string]json.RawMessage
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatalf("decode event: %v", err)
		}
		return state
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for state event")
		return nil
	}
}

func waitDashboardDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cancellation")
	}
}

func TestDashboardStreamSharedProducerAndReconnect(t *testing.T) {
	var stream dashboardStream
	var calls atomic.Int32
	var revision atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	collect := func(ctx context.Context) map[string]any {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return map[string]any{"status": "ok", "approvals": revision.Load()}
	}
	first, stopFirst := stream.subscribe(collect)
	defer stopFirst()
	waitDashboardDone(t, started)
	second, stopSecond := stream.subscribe(collect)
	defer stopSecond()
	close(release)
	initial := receiveDashboardEvent(t, first.events)
	if !reflect.DeepEqual(initial, receiveDashboardEvent(t, second.events)) || len(initial) != 2 {
		t.Fatal("subscribers did not receive the same full snapshot")
	}
	if calls.Load() != 1 {
		t.Fatalf("collected %d times for two initial subscribers", calls.Load())
	}
	revision.Store(1)
	updated := receiveDashboardEvent(t, first.events)
	if len(updated) != 1 || string(updated["approvals"]) != "1" {
		t.Fatalf("expected only changed approvals section, got %s", updated)
	}
	if !reflect.DeepEqual(updated, receiveDashboardEvent(t, second.events)) {
		t.Fatal("subscribers received different deltas")
	}
	stopFirst()
	stream.mu.Lock()
	run := stream.run
	remaining := len(run.clients)
	stream.mu.Unlock()
	if remaining != 1 || run.ctx.Err() != nil {
		t.Fatal("disconnecting one subscriber stopped the shared producer")
	}
	// Reconnecting while another browser is active must not start a collector.
	before := calls.Load()
	reconnected, stopReconnected := stream.subscribe(collect)
	defer stopReconnected()
	full := receiveDashboardEvent(t, reconnected.events)
	if len(full) != 2 || string(full["approvals"]) != "1" || string(full["status"]) != `"ok"` {
		t.Fatalf("reconnect did not receive latest full state: %s", full)
	}
	if calls.Load() != before {
		t.Fatal("reconnect triggered another collection")
	}
	stopSecond()
	stopReconnected()
	waitDashboardDone(t, run.done)
	stream.mu.Lock()
	idle := stream.run == nil
	stream.mu.Unlock()
	if !idle {
		t.Fatal("producer remains active without subscribers")
	}
	// A reconnect after the idle sampler stops starts with current state.
	revision.Store(2)
	fresh, stopFresh := stream.subscribe(collect)
	defer stopFresh()
	full = receiveDashboardEvent(t, fresh.events)
	if len(full) != 2 || string(full["approvals"]) != "2" {
		t.Fatalf("idle reconnect did not receive a fresh full snapshot: %s", full)
	}
}

func TestDashboardStreamCancelsInFlightCollection(t *testing.T) {
	var stream dashboardStream
	started := make(chan struct{})
	canceled := make(chan struct{})
	_, unsubscribe := stream.subscribe(func(ctx context.Context) map[string]any {
		close(started)
		<-ctx.Done()
		close(canceled)
		return map[string]any{"status": "ok"}
	})
	waitDashboardDone(t, started)
	unsubscribed := make(chan struct{})
	go func() {
		unsubscribe()
		close(unsubscribed)
	}()
	waitDashboardDone(t, canceled)
	waitDashboardDone(t, unsubscribed)
}

func TestDashboardStreamDisconnectsSlowClient(t *testing.T) {
	var stream dashboardStream
	started := make(chan struct{})
	release := make(chan struct{})
	client, unsubscribe := stream.subscribe(func(ctx context.Context) map[string]any {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return map[string]any{"status": "ok"}
	})
	defer unsubscribe()
	waitDashboardDone(t, started)
	// Fill the bounded queue before the initial collection is published.
	for range dashboardClientBuffer {
		client.events <- []byte(`{}`)
	}
	close(release)
	waitDashboardDone(t, client.done)
}

func TestDashboardStateDiffIgnoresMapOrderAndPreservesClears(t *testing.T) {
	before := map[string]json.RawMessage{
		"status":       json.RawMessage(`"ok"`),
		"approvals":    json.RawMessage(`[{"job_id":"job-1"}]`),
		"blazo_online": json.RawMessage(`true`),
	}
	after := map[string]json.RawMessage{
		"blazo_online": json.RawMessage(`false`),
		"approvals":    json.RawMessage(`[]`),
		"status":       json.RawMessage(`"ok"`),
	}
	changed := dashboardStateDiff(before, after)
	if len(changed) != 2 || string(changed["approvals"]) != "[]" || string(changed["blazo_online"]) != "false" {
		t.Fatalf("unexpected diff: %s", changed)
	}
	if len(dashboardStateDiff(after, after)) != 0 {
		t.Fatal("unchanged state generated an event")
	}
}

func openDashboardSSE(t *testing.T, client *http.Client, url string) (*http.Response, <-chan []byte) {
	t.Helper()
	resp, err := client.Get(url + "/api/v1/dashboard/stream")
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected stream response: %d %v", resp.StatusCode, resp.Header)
	}
	if resp.Header.Get("Cache-Control") != "no-cache" || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("missing streaming headers: %v", resp.Header)
	}
	events := make(chan []byte, 16)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 4096), 1024*1024)
		stateEvent := false
		for scanner.Scan() {
			line := scanner.Text()
			if line == "event: state" {
				stateEvent = true
			} else if line == "" {
				stateEvent = false
			} else if stateEvent && strings.HasPrefix(line, "data: ") {
				select {
				case events <- []byte(strings.TrimPrefix(line, "data: ")):
				default:
					return
				}
			}
		}
	}()
	return resp, events
}

func TestDashboardSSEHTTPStateUpdatesAndShutdown(t *testing.T) {
	var blazoRevision atomic.Int32
	blazo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blazoRevision.Load() == 0 {
			io.WriteString(w, `{"runs":[]}`)
		} else {
			io.WriteString(w, `{"runs":[{"run_id":"run-1","status":"running"}]}`)
		}
	}))
	defer blazo.Close()
	cfg := &config.Config{
		BlazoEnabled:  true,
		BlazoEndpoint: blazo.URL,
		MezonCLIBin:   filepath.Join(t.TempDir(), "missing-mezon-cli"),
	}
	store := engine.NewStore(time.Minute)
	dispatcher := engine.NewDispatcher(1, store, engine.NewWorktreeManager(filepath.Join(t.TempDir(), "wt")), nil)
	pipeline := &dashboardBlockingPipeline{started: make(chan struct{})}
	dispatcher.RegisterPipeline(pipeline)
	dispatcher.Start()
	defer dispatcher.Shutdown()
	approvals := mezonbot.NewApprovalStore()
	service := mezonbot.NewService(cfg, dispatcher, store, approvals)
	server := NewServer(dispatcher, store).WithMezonService(cfg, service)
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	ts := httptest.NewUnstartedServer(server.Handler())
	ts.Config.BaseContext = func(net.Listener) context.Context { return requestCtx }
	ts.Start()
	defer ts.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	resp, events := openDashboardSSE(t, client, ts.URL)
	defer resp.Body.Close()
	initial := receiveDashboardEvent(t, events)
	for _, key := range []string{"status", "config", "pipelines", "active_jobs", "approvals", "ingestors", "blazo_online", "blazo_runs", "event_rules", "event_stream", "correlation_contexts"} {
		if _, ok := initial[key]; !ok {
			t.Fatalf("initial snapshot missing %s", key)
		}
	}
	stateResp, err := client.Get(ts.URL + "/api/v1/dashboard/state")
	if err != nil {
		t.Fatal(err)
	}
	var getState map[string]json.RawMessage
	err = json.NewDecoder(stateResp.Body).Decode(&getState)
	stateResp.Body.Close()
	if err != nil || !reflect.DeepEqual(initial, getState) {
		t.Fatalf("GET state and SSE snapshots differ: error=%v", err)
	}

	approvals.Save(&mezonbot.ApprovalRecord{JobID: "job-1", Status: mezonbot.ApprovalPending})
	server.mu.Lock()
	server.webhooksReceived++
	server.mu.Unlock()
	blazoRevision.Store(1)
	if err := dispatcher.Submit(engine.Job{ID: "active-1", IdempotencyKey: "stream-active-1", PipelineName: pipeline.Name()}); err != nil {
		t.Fatal(err)
	}
	waitDashboardDone(t, pipeline.started)
	seen := make(map[string]bool)
	for len(seen) < 4 {
		update := receiveDashboardEvent(t, events)
		for key := range update {
			switch key {
			case "approvals", "ingestors", "blazo_runs", "active_jobs":
				seen[key] = true
			default:
				t.Fatalf("unchanged section %q was resent", key)
			}
		}
	}
	// An HTTP reconnect receives all sections, not the previous partial event.
	reconnected, reconnectEvents := openDashboardSSE(t, client, ts.URL)
	defer reconnected.Body.Close()
	full := receiveDashboardEvent(t, reconnectEvents)
	if len(full) != len(initial) || string(full["approvals"]) == "[]" || string(full["blazo_runs"]) == "[]" {
		t.Fatalf("reconnect snapshot incomplete: %s", full)
	}
	server.dashboardStream.mu.Lock()
	run := server.dashboardStream.run
	server.dashboardStream.mu.Unlock()
	cancelRequests()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if err := ts.Config.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("graceful shutdown blocked on SSE: %v", err)
	}
	waitDashboardDone(t, run.done)
}

type dashboardBlockingPipeline struct {
	started chan struct{}
}

func (p *dashboardBlockingPipeline) Name() string { return "dashboard-stream-test" }

func (p *dashboardBlockingPipeline) Execute(ctx context.Context, _ map[string]any) (string, error) {
	close(p.started)
	<-ctx.Done()
	return "", ctx.Err()
}
