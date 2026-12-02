package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type SpanType string

const (
	SpanTypeAgent   SpanType = "agent"
	SpanTypeLLM     SpanType = "llm"
	SpanTypeTool    SpanType = "tool"
	SpanTypeError   SpanType = "error"
	SpanTypeSession SpanType = "session"
)

// OTLP/HTTP JSON wire structures consumed by Blazo Collector.
type otlpAnyValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
	IntValue    *int64   `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

type otlpEvent struct {
	TimeUnixNano string         `json:"timeUnixNano"`
	Name         string         `json:"name"`
	Attributes   []otlpKeyValue `json:"attributes,omitempty"`
}

type otlpSpan struct {
	TraceID           string         `json:"traceId"`
	SpanID            string         `json:"spanId"`
	ParentSpanID      string         `json:"parentSpanId,omitempty"`
	Name              string         `json:"name"`
	Kind              int            `json:"kind,omitempty"`
	StartTimeUnixNano string         `json:"startTimeUnixNano"`
	EndTimeUnixNano   string         `json:"endTimeUnixNano,omitempty"`
	Attributes        []otlpKeyValue `json:"attributes,omitempty"`
	Events            []otlpEvent    `json:"events,omitempty"`
	Status            *otlpStatus    `json:"status,omitempty"`
}

type otlpScopeSpans struct {
	Scope map[string]string `json:"scope,omitempty"`
	Spans []otlpSpan        `json:"spans"`
}

type otlpResource struct {
	Attributes []otlpKeyValue `json:"attributes,omitempty"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type exportTraceServiceRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpLogRecord struct {
	TimeUnixNano         string         `json:"timeUnixNano"`
	ObservedTimeUnixNano string         `json:"observedTimeUnixNano"`
	SeverityNumber       int            `json:"severityNumber"`
	SeverityText         string         `json:"severityText"`
	Body                 otlpAnyValue   `json:"body"`
	Attributes           []otlpKeyValue `json:"attributes,omitempty"`
	TraceID              string         `json:"traceId"`
	SpanID               string         `json:"spanId,omitempty"`
}

type otlpScopeLogs struct {
	Scope      map[string]string `json:"scope,omitempty"`
	LogRecords []otlpLogRecord   `json:"logRecords"`
}

type otlpResourceLogs struct {
	Resource  otlpResource    `json:"resource"`
	ScopeLogs []otlpScopeLogs `json:"scopeLogs"`
}

type exportLogsServiceRequest struct {
	ResourceLogs []otlpResourceLogs `json:"resourceLogs"`
}

type Client struct {
	mu         sync.RWMutex
	endpoint   string
	enabled    bool
	httpClient *http.Client
}

func NewClient(endpoint string, enabled bool) *Client {
	cleanEndpoint := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if cleanEndpoint == "" {
		cleanEndpoint = "http://127.0.0.1:4318"
	}
	return &Client{
		endpoint: cleanEndpoint,
		enabled:  enabled,
		httpClient: &http.Client{
			Timeout: 3 * time.Second,
		},
	}
}

// Reconfigure updates the Blazo endpoint and enabled flag dynamically under lock.
func (c *Client) Reconfigure(endpoint string, enabled bool) {
	if c == nil {
		return
	}
	cleanEndpoint := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if cleanEndpoint == "" {
		cleanEndpoint = "http://127.0.0.1:4318"
	}
	c.mu.Lock()
	c.endpoint = cleanEndpoint
	c.enabled = enabled
	c.mu.Unlock()
}

func (c *Client) IsEnabled() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	enabled := c.enabled
	c.mu.RUnlock()
	return enabled
}

type RunTracker struct {
	client     *Client
	runID      string
	rootSpanID string
	agentName  string
	startTime  time.Time
	baseAttrs  map[string]any
	spanSeq    atomic.Int64

	mu     sync.Mutex
	tokens int
	cost   float64
}

func (c *Client) StartRun(ctx context.Context, runID, agentName string, attrs map[string]any) *RunTracker {
	now := time.Now()
	baseAttrs := make(map[string]any, len(attrs))
	for k, v := range attrs {
		baseAttrs[k] = v
	}

	rt := &RunTracker{
		client:     c,
		runID:      runID,
		rootSpanID: runID + "-root",
		agentName:  agentName,
		startTime:  now,
		baseAttrs:  baseAttrs,
	}

	if !c.IsEnabled() {
		return rt
	}

	// Emit initial log so Blazo immediately registers the run as "running" over SSE.
	rt.Log(ctx, "info", fmt.Sprintf("Run %s started for %s", runID, agentName), rt.rootSpanID, baseAttrs)
	// Emit session initialization span.
	rt.RecordSpan(ctx, "session.init", SpanTypeSession, now, time.Now(), baseAttrs, nil)

	return rt
}

func (r *RunTracker) RunID() string {
	if r == nil {
		return ""
	}
	return r.runID
}

func (r *RunTracker) RootSpanID() string {
	if r == nil {
		return ""
	}
	return r.rootSpanID
}

func (r *RunTracker) AddTokensAndCost(tokens int, cost float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if tokens > 0 {
		r.tokens += tokens
	}
	if cost > 0 {
		r.cost += cost
	}
}

func (r *RunTracker) SetTokensAndCost(tokens int, cost float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if tokens > 0 {
		r.tokens = tokens
	}
	if cost > 0 {
		r.cost = cost
	}
}

func (r *RunTracker) RecordSpan(
	ctx context.Context,
	name string,
	spanType SpanType,
	startTime, endTime time.Time,
	attrs map[string]any,
	spanErr error,
) string {
	if r == nil || !r.client.IsEnabled() {
		return ""
	}

	seq := r.spanSeq.Add(1)
	spanID := fmt.Sprintf("%s-span-%d", r.runID, seq)

	if endTime.Before(startTime) {
		endTime = startTime
	}

	merged := make(map[string]any, len(attrs)+2)
	for k, v := range attrs {
		merged[k] = v
	}
	merged["blazo.type"] = string(spanType)

	status := &otlpStatus{Code: 1} // OK
	var events []otlpEvent
	if spanErr != nil {
		status = &otlpStatus{
			Code:    2, // ERROR
			Message: spanErr.Error(),
		}
		errType := "Error"
		if t, ok := attrs["error.type"].(string); ok && t != "" {
			errType = t
		}
		events = append(events, otlpEvent{
			TimeUnixNano: formatNano(endTime),
			Name:         "exception",
			Attributes: toOtlpAttributes(map[string]any{
				"exception.type":    errType,
				"exception.message": spanErr.Error(),
			}),
		})
	}

	span := otlpSpan{
		TraceID:           r.runID,
		SpanID:            spanID,
		ParentSpanID:      r.rootSpanID,
		Name:              name,
		Kind:              1,
		StartTimeUnixNano: formatNano(startTime),
		EndTimeUnixNano:   formatNano(endTime),
		Attributes:        toOtlpAttributes(merged),
		Events:            events,
		Status:            status,
	}

	r.client.sendSpans(ctx, r.agentName, []otlpSpan{span})
	return spanID
}

func (r *RunTracker) Log(ctx context.Context, level, message, spanID string, attrs map[string]any) {
	if r == nil || !r.client.IsEnabled() {
		return
	}

	nowNano := formatNano(time.Now())
	if spanID == "" {
		spanID = r.rootSpanID
	}

	merged := make(map[string]any, len(attrs)+1)
	for k, v := range attrs {
		merged[k] = v
	}
	merged["blazo.agent"] = r.agentName

	rec := otlpLogRecord{
		TimeUnixNano:         nowNano,
		ObservedTimeUnixNano: nowNano,
		SeverityNumber:       severityNumber(level),
		SeverityText:         strings.ToLower(level),
		Body:                 otlpAnyValue{StringValue: &message},
		Attributes:           toOtlpAttributes(merged),
		TraceID:              r.runID,
		SpanID:               spanID,
	}

	req := exportLogsServiceRequest{
		ResourceLogs: []otlpResourceLogs{
			{
				Resource: otlpResource{
					Attributes: toOtlpAttributes(map[string]any{
						"service.name": r.agentName,
					}),
				},
				ScopeLogs: []otlpScopeLogs{
					{
						Scope:      map[string]string{"name": "blazo", "version": "1.0.0"},
						LogRecords: []otlpLogRecord{rec},
					},
				},
			},
		},
	}

	r.client.postJSON(ctx, "/v1/logs", req)
}

func (r *RunTracker) Finish(ctx context.Context, extraAttrs map[string]any, runErr error) {
	if r == nil || !r.client.IsEnabled() {
		return
	}

	endTime := time.Now()
	if endTime.Before(r.startTime) {
		endTime = r.startTime
	}

	r.mu.Lock()
	tokens := r.tokens
	cost := r.cost
	r.mu.Unlock()

	attrs := make(map[string]any, len(r.baseAttrs)+len(extraAttrs)+5)
	for k, v := range r.baseAttrs {
		attrs[k] = v
	}
	for k, v := range extraAttrs {
		attrs[k] = v
	}
	attrs["blazo.run"] = true
	attrs["blazo.agent"] = r.agentName
	attrs["blazo.type"] = string(SpanTypeAgent)
	if tokens > 0 {
		attrs["blazo.tokens"] = tokens
	}
	if cost > 0 {
		attrs["blazo.cost"] = cost
	}

	status := &otlpStatus{Code: 1}
	var events []otlpEvent
	if runErr != nil {
		status = &otlpStatus{
			Code:    2,
			Message: runErr.Error(),
		}
		events = append(events, otlpEvent{
			TimeUnixNano: formatNano(endTime),
			Name:         "exception",
			Attributes: toOtlpAttributes(map[string]any{
				"exception.type":    "PipelineError",
				"exception.message": runErr.Error(),
			}),
		})
		r.Log(ctx, "error", fmt.Sprintf("Run %s failed: %v", r.runID, runErr), r.rootSpanID, extraAttrs)
	} else {
		r.Log(ctx, "info", fmt.Sprintf("Run %s completed successfully", r.runID), r.rootSpanID, map[string]any{
			"tokens": tokens,
			"cost":   cost,
		})
	}

	rootSpan := otlpSpan{
		TraceID:           r.runID,
		SpanID:            r.rootSpanID,
		ParentSpanID:      "",
		Name:              r.agentName,
		Kind:              1,
		StartTimeUnixNano: formatNano(r.startTime),
		EndTimeUnixNano:   formatNano(endTime),
		Attributes:        toOtlpAttributes(attrs),
		Events:            events,
		Status:            status,
	}

	r.client.sendSpans(ctx, r.agentName, []otlpSpan{rootSpan})
}

func (c *Client) sendSpans(ctx context.Context, serviceName string, spans []otlpSpan) {
	req := exportTraceServiceRequest{
		ResourceSpans: []otlpResourceSpans{
			{
				Resource: otlpResource{
					Attributes: toOtlpAttributes(map[string]any{
						"service.name": serviceName,
					}),
				},
				ScopeSpans: []otlpScopeSpans{
					{
						Scope: map[string]string{"name": "blazo", "version": "1.0.0"},
						Spans: spans,
					},
				},
			},
		},
	}
	c.postJSON(ctx, "/v1/traces", req)
}

func (c *Client) postJSON(ctx context.Context, path string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		log.Printf("[Blazo] marshal payload error: %v", err)
		return
	}

	reqCtx := ctx
	if reqCtx == nil || reqCtx.Err() != nil {
		reqCtx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(reqCtx, 2*time.Second)
	defer cancel()

	c.mu.RLock()
	enabled := c.enabled
	endpoint := c.endpoint
	c.mu.RUnlock()
	if !enabled {
		return
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint+path, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Non-fatal: collector might not be running.
		return
	}
	_ = resp.Body.Close()
}

func formatNano(t time.Time) string {
	return fmt.Sprintf("%d", t.UnixNano())
}

func severityNumber(level string) int {
	switch strings.ToLower(level) {
	case "fatal":
		return 21
	case "error":
		return 17
	case "warn", "warning":
		return 13
	case "info":
		return 9
	case "debug":
		return 5
	default:
		return 1
	}
}

func toOtlpAttributes(attrs map[string]any) []otlpKeyValue {
	if len(attrs) == 0 {
		return nil
	}
	res := make([]otlpKeyValue, 0, len(attrs))
	for k, v := range attrs {
		if v == nil {
			continue
		}
		switch val := v.(type) {
		case string:
			s := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &s}})
		case bool:
			b := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{BoolValue: &b}})
		case int:
			i := int64(val)
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{IntValue: &i}})
		case int64:
			i := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{IntValue: &i}})
		case float64:
			d := val
			res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{DoubleValue: &d}})
		default:
			if b, err := json.Marshal(val); err == nil {
				s := string(b)
				res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &s}})
			} else {
				s := fmt.Sprintf("%v", val)
				res = append(res, otlpKeyValue{Key: k, Value: otlpAnyValue{StringValue: &s}})
			}
		}
	}
	return res
}
