package eventbus

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Event represents a single immutable event published onto the Event Bus / Message Queue.
type Event struct {
	ID              string         `json:"id"`
	Topic           string         `json:"topic"`
	CorrelationID   string         `json:"correlation_id"`
	Source          string         `json:"source"`
	MatchedRuleID   string         `json:"matched_rule_id,omitempty"`
	ActionTriggered string         `json:"action_triggered,omitempty"`
	Summary         string         `json:"summary"`
	Payload         map[string]any `json:"payload,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
}

// CorrelationContext stores shared state across asynchronous events
// belonging to the same logical workflow run via CorrelationID.
type CorrelationContext struct {
	CorrelationID string         `json:"correlation_id"`
	FlowType      string         `json:"flow_type"`
	Title         string         `json:"title"`
	State         string         `json:"state"`
	JobID         string         `json:"job_id,omitempty"`
	Data          map[string]any `json:"data"`
	CheckLogs     []string       `json:"check_logs,omitempty"`
	EventIDs      []string       `json:"event_ids"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// EventRule defines a reactive subscription: ON Event (Topic + Filter) -> MQ -> DO Action.
type EventRule struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Group          string `json:"group"`
	Enabled        bool   `json:"enabled"`
	SourceConn     string `json:"source_connector"`
	OnEvent        string `json:"on_event"`
	FilterExpr     string `json:"filter_expr"`
	CorrelationKey string `json:"correlation_key"`
	TargetConn     string `json:"target_connector"`
	DoAction       string `json:"do_action"`
	ActionParams   string `json:"action_params"`
	EmitsNextEvent string `json:"emits_next_event,omitempty"`
	HitsCount      int    `json:"hits_count"`
	LastTriggered  string `json:"last_triggered,omitempty"`
}

// CorrelationResolver computes a deterministic CorrelationID for a given pipeline and job payload.
type CorrelationResolver func(payload map[string]any) string

type Bus struct {
	mu                   sync.RWMutex
	events               []Event
	maxEvts              int
	contexts             map[string]*CorrelationContext
	rules                []*EventRule
	correlationResolvers map[string]CorrelationResolver
}

var (
	defaultBusOnce sync.Once
	defaultBus     *Bus
)

// Default returns the singleton Event Bus & Correlation Context Store.
func Default() *Bus {
	defaultBusOnce.Do(func() {
		defaultBus = NewBus(250)
	})
	return defaultBus
}

func NewBus(maxEvents int) *Bus {
	if maxEvents <= 0 {
		maxEvents = 250
	}
	return &Bus{
		events:               make([]Event, 0, maxEvents),
		maxEvts:              maxEvents,
		contexts:             make(map[string]*CorrelationContext),
		rules:                []*EventRule{},
		correlationResolvers: make(map[string]CorrelationResolver),
	}
}

// RegisterRules adds plugin/extension rules to the bus, deduplicating by rule ID.
func (b *Bus) RegisterRules(rules ...*EventRule) {
	if len(rules) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	existing := make(map[string]int, len(b.rules))
	for i, r := range b.rules {
		existing[r.ID] = i
	}
	for _, r := range rules {
		if r == nil || r.ID == "" {
			continue
		}
		cp := *r
		if idx, ok := existing[cp.ID]; ok {
			// Preserve existing hit count & enabled toggle if already registered.
			cp.HitsCount = b.rules[idx].HitsCount
			cp.LastTriggered = b.rules[idx].LastTriggered
			cp.Enabled = b.rules[idx].Enabled
			b.rules[idx] = &cp
			continue
		}
		existing[cp.ID] = len(b.rules)
		b.rules = append(b.rules, &cp)
	}
}

// RegisterCorrelationResolver binds a correlation ID formatter for a named pipeline.
func (b *Bus) RegisterCorrelationResolver(pipeline string, fn CorrelationResolver) {
	if pipeline == "" || fn == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.correlationResolvers[pipeline] = fn
}

// Publish records an Event on the bus, updates the CorrelationContext,
// and increments the matched rule's hit counter.
func (b *Bus) Publish(topic, correlationID, source, matchedRuleID, actionTriggered, summary string, payload map[string]any) Event {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	evtID := fmt.Sprintf("evt-%d", now.UnixNano())
	if correlationID == "" {
		correlationID = fmt.Sprintf("corr:%d", now.UnixNano())
	}

	copiedPayload := make(map[string]any, len(payload))
	for k, v := range payload {
		copiedPayload[k] = v
	}

	evt := Event{
		ID:              evtID,
		Topic:           topic,
		CorrelationID:   correlationID,
		Source:          source,
		MatchedRuleID:   matchedRuleID,
		ActionTriggered: actionTriggered,
		Summary:         summary,
		Payload:         copiedPayload,
		CreatedAt:       now,
	}

	b.events = append(b.events, evt)
	if len(b.events) > b.maxEvts {
		b.events = b.events[len(b.events)-b.maxEvts:]
	}

	if matchedRuleID != "" {
		for _, r := range b.rules {
			if r.ID == matchedRuleID {
				r.HitsCount++
				r.LastTriggered = now.Format(time.RFC3339)
				break
			}
		}
	}

	ctxObj, exists := b.contexts[correlationID]
	if !exists {
		flowType := deriveFlowType(source, payload)
		ctxObj = &CorrelationContext{
			CorrelationID: correlationID,
			FlowType:      flowType,
			Title:         summary,
			State:         "ACTIVE",
			Data:          make(map[string]any),
			EventIDs:      make([]string, 0, 8),
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		b.contexts[correlationID] = ctxObj
	}

	ctxObj.UpdatedAt = now
	ctxObj.EventIDs = append(ctxObj.EventIDs, evtID)
	for k, v := range payload {
		if k == "check_logs" {
			if logs, ok := v.([]string); ok {
				ctxObj.CheckLogs = logs
			}
			continue
		}
		ctxObj.Data[k] = v
	}
	if jid, ok := payload["job_id"].(string); ok && jid != "" {
		ctxObj.JobID = jid
	}
	if st, ok := payload["context_state"].(string); ok && st != "" {
		ctxObj.State = st
	}
	if title, ok := payload["context_title"].(string); ok && title != "" {
		ctxObj.Title = title
	}

	return evt
}

func deriveFlowType(source string, payload map[string]any) string {
	if ft, ok := payload["flow_type"].(string); ok && strings.TrimSpace(ft) != "" {
		return ft
	}
	if p, ok := payload["pipeline"].(string); ok && strings.TrimSpace(p) != "" {
		return p
	}
	if strings.TrimSpace(source) != "" {
		return source
	}
	return "workflow"
}

// AppendCheckLog appends a polling log entry to a CorrelationContext without flooding the main event list.
func (b *Bus) AppendCheckLog(correlationID string, logLine string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctxObj, ok := b.contexts[correlationID]; ok {
		ctxObj.CheckLogs = append(ctxObj.CheckLogs, logLine)
		ctxObj.UpdatedAt = time.Now()
	}
}

func (b *Bus) ListEvents() []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Event, len(b.events))
	for i := range b.events {
		out[i] = b.events[len(b.events)-1-i]
	}
	return out
}

func (b *Bus) ListContexts() []*CorrelationContext {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]*CorrelationContext, 0, len(b.contexts))
	for _, c := range b.contexts {
		copied := *c
		copiedData := make(map[string]any, len(c.Data))
		for k, v := range c.Data {
			copiedData[k] = v
		}
		copied.Data = copiedData
		out = append(out, &copied)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func (b *Bus) ListRules() []*EventRule {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]*EventRule, 0, len(b.rules))
	for _, r := range b.rules {
		copied := *r
		out = append(out, &copied)
	}
	return out
}

func (b *Bus) UpdateRule(updated EventRule) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.rules {
		if r.ID == updated.ID {
			r.Name = updated.Name
			r.Enabled = updated.Enabled
			r.OnEvent = updated.OnEvent
			r.FilterExpr = updated.FilterExpr
			r.CorrelationKey = updated.CorrelationKey
			r.DoAction = updated.DoAction
			r.ActionParams = updated.ActionParams
			return true
		}
	}
	return false
}

// CorrelationIDForJob resolves a deterministic CorrelationID via explicit payload key,
// registered pipeline resolvers, or a generic pipeline:job fallback.
func (b *Bus) CorrelationIDForJob(pipeline string, payload map[string]any) string {
	if cid, ok := payload["correlation_id"].(string); ok && cid != "" {
		return cid
	}
	b.mu.RLock()
	resolver := b.correlationResolvers[pipeline]
	b.mu.RUnlock()
	if resolver != nil {
		if cid := strings.TrimSpace(resolver(payload)); cid != "" {
			return cid
		}
	}
	jobID, _ := payload["job_id"].(string)
	if jobID != "" {
		if pipeline != "" {
			return fmt.Sprintf("corr:%s:%s", pipeline, jobID)
		}
		return fmt.Sprintf("corr:job:%s", jobID)
	}
	if pipeline != "" {
		return fmt.Sprintf("corr:%s:%d", pipeline, time.Now().UnixNano())
	}
	return fmt.Sprintf("corr:job:%d", time.Now().UnixNano())
}

// CorrelationIDForJob computes a deterministic CorrelationID using the default EventBus.
func CorrelationIDForJob(pipeline string, payload map[string]any) string {
	return Default().CorrelationIDForJob(pipeline, payload)
}
