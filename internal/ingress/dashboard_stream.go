package ingress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	dashboardSampleInterval    = time.Second
	dashboardHeartbeatInterval = 15 * time.Second
	dashboardWriteTimeout      = 5 * time.Second
	dashboardClientBuffer      = 4
)

// dashboardStream owns one sampler while clients are connected. Its immutable
// encoded snapshots are shared by every browser, including reconnecting clients.
type dashboardStream struct {
	mu        sync.Mutex
	collectMu sync.Mutex
	run       *dashboardStreamRun
}

type dashboardStreamRun struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	clients map[*dashboardStreamClient]struct{}
	latest  map[string]json.RawMessage
	full    []byte
}

type dashboardStreamClient struct {
	events chan []byte
	done   chan struct{}
}

func (d *dashboardStream) subscribe(collect func(context.Context) map[string]any) (*dashboardStreamClient, func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	client := &dashboardStreamClient{
		events: make(chan []byte, dashboardClientBuffer),
		done:   make(chan struct{}),
	}
	run := d.run
	if run == nil {
		ctx, cancel := context.WithCancel(context.Background())
		run = &dashboardStreamRun{
			ctx:     ctx,
			cancel:  cancel,
			done:    make(chan struct{}),
			clients: make(map[*dashboardStreamClient]struct{}),
		}
		d.run = run
		go d.produce(run, collect)
	}
	run.clients[client] = struct{}{}
	if run.full != nil {
		client.events <- run.full
	}
	return client, func() {
		d.mu.Lock()
		d.removeClient(run, client)
		last := len(run.clients) == 0
		d.mu.Unlock()
		if last {
			<-run.done
		}
	}
}

// removeClient requires d.mu. A slow client must reconnect for a full snapshot;
// dropping individual deltas would otherwise leave its state inconsistent.
func (d *dashboardStream) removeClient(run *dashboardStreamRun, client *dashboardStreamClient) {
	if _, ok := run.clients[client]; !ok {
		return
	}
	delete(run.clients, client)
	close(client.done)
	if len(run.clients) == 0 {
		run.cancel()
		if d.run == run {
			d.run = nil
		}
	}
}

func (d *dashboardStream) produce(run *dashboardStreamRun, collect func(context.Context) map[string]any) {
	defer close(run.done)
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		for client := range run.clients {
			d.removeClient(run, client)
		}
	}()
	ticker := time.NewTicker(dashboardSampleInterval)
	defer ticker.Stop()
	for {
		if run.ctx.Err() != nil {
			return
		}
		// A reconnect cannot overlap collection with a canceled producer whose
		// underlying status probes are still unwinding.
		d.collectMu.Lock()
		if run.ctx.Err() != nil {
			d.collectMu.Unlock()
			return
		}
		state := collect(run.ctx)
		d.collectMu.Unlock()
		next := make(map[string]json.RawMessage, len(state))
		for key, value := range state {
			encoded, err := json.Marshal(value)
			if err != nil {
				return
			}
			next[key] = encoded
		}
		d.mu.Lock()
		if run.ctx.Err() != nil {
			d.mu.Unlock()
			return
		}
		changed := dashboardStateDiff(run.latest, next)
		if len(changed) > 0 {
			// RawMessage values were already validated above; map keys are sorted
			// by encoding/json so comparisons and wire output stay deterministic.
			full, _ := json.Marshal(next)
			partial, _ := json.Marshal(changed)
			run.latest = next
			run.full = full
			for client := range run.clients {
				select {
				case client.events <- partial:
				default:
					d.removeClient(run, client)
				}
			}
		}
		d.mu.Unlock()
		select {
		case <-run.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func dashboardStateDiff(previous, next map[string]json.RawMessage) map[string]json.RawMessage {
	changed := make(map[string]json.RawMessage)
	for key, value := range next {
		if !bytes.Equal(previous[key], value) {
			changed[key] = value
		}
	}
	return changed
}

func (s *Server) handleDashboardStream(w http.ResponseWriter, r *http.Request) {
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	write := func(event []byte) error {
		// net/http supports deadlines; recorder/wrapper writers may not.
		if err := controller.SetWriteDeadline(time.Now().Add(dashboardWriteTimeout)); err != nil && err != http.ErrNotSupported {
			return err
		}
		var err error
		if event == nil {
			_, err = fmt.Fprint(w, ": heartbeat\n\n")
		} else {
			_, err = fmt.Fprintf(w, "event: state\ndata: %s\n\n", event)
		}
		if err != nil {
			return err
		}
		return controller.Flush()
	}
	defer controller.SetWriteDeadline(time.Time{})
	client, unsubscribe := s.dashboardStream.subscribe(s.dashboardSnapshot)
	defer unsubscribe()
	heartbeat := time.NewTicker(dashboardHeartbeatInterval)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-client.done:
			return
		case event := <-client.events:
			if err := write(event); err != nil {
				return
			}
		case <-heartbeat.C:
			if err := write(nil); err != nil {
				return
			}
		}
	}
}
