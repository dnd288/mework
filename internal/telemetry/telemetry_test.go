package telemetry_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mework/internal/telemetry"
)

func TestBuildAgentCommandArgs(t *testing.T) {
	args := telemetry.BuildAgentCommandArgs("claude", "review PR", true)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--output-format stream-json") || !strings.Contains(joined, "--verbose") || !strings.Contains(joined, "-p review PR") {
		t.Fatalf("unexpected claude args: %v", args)
	}

	piArgs := telemetry.BuildAgentCommandArgs("/usr/local/bin/pi", "review PR", true)
	if len(piArgs) != 4 || piArgs[1] != "--mode" || piArgs[2] != "json" {
		t.Fatalf("unexpected pi args: %v", piArgs)
	}

	plainArgs := telemetry.BuildAgentCommandArgs("claude", "review PR", false)
	plainJoined := strings.Join(plainArgs, " ")
	if plainArgs[0] != "-p" || strings.Contains(plainJoined, "stream-json") {
		t.Fatalf("unexpected plain args: %v", plainArgs)
	}

	agyArgs := telemetry.BuildAgentCommandArgs("agy", "/pr-review https://github.com/org/repo/pull/1", true)
	agyJoined := strings.Join(agyArgs, " ")
	if !strings.Contains(agyJoined, "--output-format stream-json") || !strings.Contains(agyJoined, "--dangerously-skip-permissions") || strings.Contains(agyJoined, "--verbose") {
		t.Fatalf("unexpected agy args: %v", agyArgs)
	}
}

func TestProcessAgyStream(t *testing.T) {
	streamInput := strings.Join([]string{
		`{"event":"init","conversation_id":"conv-1","init":{"cwd":"/workspace/demo-app","permission_mode":"always-proceed"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":0,"state":"DONE","step_type":"user_input"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"README.md"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":1,"state":"DONE","step_type":"tool","tool_name":"read_file","duration_seconds":0.02,"tool_info":{"name":"read_file","parameters":{"Path":"README.md"},"output":"10 lines"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"ACTIVE","step_type":"agent_response","text_delta":"PR #101 LGTM"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"\n","duration_seconds":2.5,"usage":{"input_tokens":500,"output_tokens":20,"total_tokens":520}}}`,
		`{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"PR #101 LGTM\n","duration_seconds":3.0,"num_turns":1,"usage":{"input_tokens":500,"output_tokens":20,"total_tokens":520}}}`,
	}, "\n")

	out, err := telemetry.ProcessAgentStream(context.Background(), strings.NewReader(streamInput), nil)
	if err != nil {
		t.Fatalf("unexpected agy stream error: %v", err)
	}
	if out != "PR #101 LGTM" {
		t.Fatalf("expected 'PR #101 LGTM', got %q", out)
	}
}

func TestProcessClaudeStreamAndBlazoExport(t *testing.T) {
	var mu sync.Mutex
	var tracePayloads []map[string]any
	var logPayloads []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)

		mu.Lock()
		switch r.URL.Path {
		case "/v1/traces":
			tracePayloads = append(tracePayloads, decoded)
		case "/v1/logs":
			logPayloads = append(logPayloads, decoded)
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"partialSuccess":{}}`))
	}))
	defer srv.Close()

	client := telemetry.NewClient(srv.URL, true)
	ctx := context.Background()

	tracker := client.StartRun(ctx, "job-test-123", "pr_review:demo", map[string]any{
		"pr_number": 42,
	})

	streamInput := strings.Join([]string{
		`{"type":"system","subtype":"init","session_id":"sess-1","model":"claude-sonnet-4-20250514"}`,
		`{"type":"assistant","message":{"model":"claude-sonnet-4-20250514","role":"assistant","content":[{"type":"thinking","thinking":"Checking git diff"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"git diff HEAD~1"}}],"usage":{"input_tokens":120,"output_tokens":45}}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"diff --git a/main.go b/main.go","is_error":false}]}}`,
		`{"type":"assistant","message":{"model":"claude-sonnet-4-20250514","role":"assistant","content":[{"type":"text","text":"PR #42 looks clean and well-structured."}],"usage":{"input_tokens":200,"output_tokens":60}}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"PR #42 looks clean and well-structured.","total_cost_usd":0.0045,"usage":{"input_tokens":320,"output_tokens":105}}`,
	}, "\n")

	out, err := telemetry.ProcessAgentStream(ctx, strings.NewReader(streamInput), tracker)
	if err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}
	if out != "PR #42 looks clean and well-structured." {
		t.Fatalf("unexpected parsed output: %q", out)
	}

	tracker.Finish(ctx, nil, nil)

	mu.Lock()
	defer mu.Unlock()

	if len(tracePayloads) < 5 {
		t.Fatalf("expected at least 5 trace exports (session.init, 2x llm.chat, tool.Bash, root), got %d", len(tracePayloads))
	}
	if len(logPayloads) < 4 {
		t.Fatalf("expected at least 4 log exports, got %d", len(logPayloads))
	}
}

func collectOtlpAttrs(raw any) map[string]any {
	out := map[string]any{}
	list, _ := raw.([]any)
	for _, item := range list {
		kv, _ := item.(map[string]any)
		key, _ := kv["key"].(string)
		valMap, _ := kv["value"].(map[string]any)
		if key == "" || valMap == nil {
			continue
		}
		if s, ok := valMap["stringValue"].(string); ok {
			out[key] = s
		} else if i, ok := valMap["intValue"]; ok {
			out[key] = i
		} else if d, ok := valMap["doubleValue"]; ok {
			out[key] = d
		} else if b, ok := valMap["boolValue"]; ok {
			out[key] = b
		}
	}
	return out
}

func TestProcessAgyStreamRichTelemetry(t *testing.T) {
	var mu sync.Mutex
	var spans []map[string]any
	var logs []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)

		mu.Lock()
		switch r.URL.Path {
		case "/v1/traces":
			rs, _ := decoded["resourceSpans"].([]any)
			for _, rItem := range rs {
				rMap, _ := rItem.(map[string]any)
				ss, _ := rMap["scopeSpans"].([]any)
				for _, sItem := range ss {
					sMap, _ := sItem.(map[string]any)
					spList, _ := sMap["spans"].([]any)
					for _, sp := range spList {
						if spMap, ok := sp.(map[string]any); ok {
							spans = append(spans, spMap)
						}
					}
				}
			}
		case "/v1/logs":
			rl, _ := decoded["resourceLogs"].([]any)
			for _, rItem := range rl {
				rMap, _ := rItem.(map[string]any)
				sl, _ := rMap["scopeLogs"].([]any)
				for _, lItem := range sl {
					lMap, _ := lItem.(map[string]any)
					recList, _ := lMap["logRecords"].([]any)
					for _, rec := range recList {
						if recMap, ok := rec.(map[string]any); ok {
							logs = append(logs, recMap)
						}
					}
				}
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"partialSuccess":{}}`))
	}))
	defer srv.Close()

	client := telemetry.NewClient(srv.URL, true)
	ctx := context.Background()
	tracker := client.StartRun(ctx, "job-agy-rich", "pr_review:demo-app", map[string]any{"pr_number": 102})

	streamInput := strings.Join([]string{
		`{"event":"init","conversation_id":"conv-1","init":{"cwd":"/workspace/demo-app","permission_mode":"always-proceed"}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"gh pr view 102 --repo acme/demo-app"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":1,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"gh pr view 102 --repo acme/demo-app"},"output":"OPEN"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/workspace/demo-app/main.go","StartLine":1,"EndLine":120}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":2,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/workspace/demo-app/main.go","StartLine":1,"EndLine":120},"output":"120 lines"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"call_mcp_tool","tool_info":{"name":"call_mcp_tool","parameters":{"ServerName":"azure-devops","ToolName":"wit_work_item","Arguments":{"id":1001}}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":3,"state":"DONE","step_type":"tool","tool_name":"call_mcp_tool","tool_info":{"name":"call_mcp_tool","parameters":{"ServerName":"azure-devops","ToolName":"wit_work_item","Arguments":{"id":1001}},"output":"ok"}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":4,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/workspace/demo-app/missing.go"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":4,"state":"ERROR","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/workspace/demo-app/missing.go"},"error":{"type":"TOOL_ERROR","message":"file does not exist"}}}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":5,"state":"ACTIVE","step_type":"agent_response","thinking_delta":"Checking missing file","text_delta":"Reviewed PR #102: "}}`,
		`{"event":"step_update","step_update":{"conversation_id":"conv-1","step_index":5,"state":"DONE","step_type":"agent_response","text_delta":"LGTM.","usage":{"input_tokens":500,"output_tokens":20,"thinking_tokens":15,"cache_read_tokens":200,"total_tokens":520}}}`,
		`{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"Reviewed PR #102: LGTM.","usage":{"input_tokens":500,"output_tokens":20,"total_tokens":520}}}`,
	}, "\n")

	out, err := telemetry.ProcessAgentStream(ctx, strings.NewReader(streamInput), tracker)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "Reviewed PR #102: LGTM." {
		t.Fatalf("unexpected output: %q", out)
	}
	tracker.Finish(ctx, nil, nil)

	mu.Lock()
	defer mu.Unlock()

	var foundCmd, foundRead, foundMCP, foundErrRead, foundLLM bool
	for _, sp := range spans {
		name, _ := sp["name"].(string)
		attrs := collectOtlpAttrs(sp["attributes"])
		switch name {
		case "tool.run_command":
			foundCmd = true
			if attrs["tool.command"] != "gh pr view 102 --repo acme/demo-app" {
				t.Fatalf("unexpected tool.command: %v", attrs["tool.command"])
			}
			if !strings.HasPrefix(attrs["tool.summary"].(string), "$ gh pr view 102") {
				t.Fatalf("unexpected run_command summary: %v", attrs["tool.summary"])
			}
		case "tool.read_file":
			if attrs["tool.path"] == "/workspace/demo-app/main.go" {
				foundRead = true
				if attrs["tool.line_range"] != "1-120" || attrs["tool.summary"] != "/workspace/demo-app/main.go:1-120" {
					t.Fatalf("unexpected read_file attrs: %+v", attrs)
				}
			} else if attrs["tool.path"] == "/workspace/demo-app/missing.go" {
				foundErrRead = true
				if attrs["tool.error"] != "TOOL_ERROR: file does not exist" {
					t.Fatalf("unexpected tool.error: %v", attrs["tool.error"])
				}
			}
		case "tool.call_mcp_tool":
			foundMCP = true
			if attrs["tool.mcp_server"] != "azure-devops" || attrs["tool.mcp_tool"] != "wit_work_item" {
				t.Fatalf("unexpected mcp attrs: %+v", attrs)
			}
		case "llm.chat":
			foundLLM = true
			if attrs["llm.response"] != "Reviewed PR #102: LGTM." {
				t.Fatalf("unexpected llm.response: %v", attrs["llm.response"])
			}
			if attrs["llm.thinking"] != "Checking missing file" {
				t.Fatalf("unexpected llm.thinking: %v", attrs["llm.thinking"])
			}
		}
	}
	if !foundCmd || !foundRead || !foundMCP || !foundErrRead || !foundLLM {
		t.Fatalf("missing expected spans: cmd=%v read=%v mcp=%v errRead=%v llm=%v", foundCmd, foundRead, foundMCP, foundErrRead, foundLLM)
	}

	var foundToolLog, foundWarnErrLog, foundChatLog bool
	for _, rec := range logs {
		sev, _ := rec["severityText"].(string)
		bodyMap, _ := rec["body"].(map[string]any)
		msg, _ := bodyMap["stringValue"].(string)
		if strings.Contains(msg, "🔧 run_command: $ gh pr view 102") {
			foundToolLog = true
		}
		if sev == "warn" && strings.Contains(msg, "⚠️ read_file failed: TOOL_ERROR: file does not exist") {
			foundWarnErrLog = true
		}
		if sev == "error" && strings.Contains(msg, "read_file") {
			t.Fatalf("tool error must be logged at warn level, got error: %s", msg)
		}
		if strings.Contains(msg, "💬 Reviewed PR #102: LGTM.") {
			foundChatLog = true
		}
	}
	if !foundToolLog || !foundWarnErrLog || !foundChatLog {
		t.Fatalf("missing expected logs: tool=%v warnErr=%v chat=%v", foundToolLog, foundWarnErrLog, foundChatLog)
	}
}

func TestProcessClaudeStreamToolErrorAndChat(t *testing.T) {
	var mu sync.Mutex
	var spans []map[string]any
	var logs []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)

		mu.Lock()
		if r.URL.Path == "/v1/traces" {
			rs, _ := decoded["resourceSpans"].([]any)
			for _, rItem := range rs {
				rMap, _ := rItem.(map[string]any)
				ss, _ := rMap["scopeSpans"].([]any)
				for _, sItem := range ss {
					sMap, _ := sItem.(map[string]any)
					spList, _ := sMap["spans"].([]any)
					for _, sp := range spList {
						if spMap, ok := sp.(map[string]any); ok {
							spans = append(spans, spMap)
						}
					}
				}
			}
		} else if r.URL.Path == "/v1/logs" {
			rl, _ := decoded["resourceLogs"].([]any)
			for _, rItem := range rl {
				rMap, _ := rItem.(map[string]any)
				sl, _ := rMap["scopeLogs"].([]any)
				for _, lItem := range sl {
					lMap, _ := lItem.(map[string]any)
					recList, _ := lMap["logRecords"].([]any)
					for _, rec := range recList {
						if recMap, ok := rec.(map[string]any); ok {
							logs = append(logs, recMap)
						}
					}
				}
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"partialSuccess":{}}`))
	}))
	defer srv.Close()

	client := telemetry.NewClient(srv.URL, true)
	ctx := context.Background()
	tracker := client.StartRun(ctx, "job-claude-err", "pr_review:demo", nil)

	streamInput := strings.Join([]string{
		`{"type":"assistant","message":{"model":"claude-sonnet-4","role":"assistant","content":[{"type":"thinking","thinking":"Inspecting file"},{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/tmp/missing.go","offset":10,"limit":20}}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ENOENT: no such file","is_error":true}]}}`,
		`{"type":"assistant","message":{"model":"claude-sonnet-4","role":"assistant","content":[{"type":"text","text":"Handled missing file."}],"usage":{"input_tokens":15,"output_tokens":5}}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"Handled missing file.","usage":{"input_tokens":25,"output_tokens":10}}`,
	}, "\n")

	out, err := telemetry.ProcessAgentStream(ctx, strings.NewReader(streamInput), tracker)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "Handled missing file." {
		t.Fatalf("unexpected output: %q", out)
	}
	tracker.Finish(ctx, nil, nil)

	mu.Lock()
	defer mu.Unlock()

	var foundLLMAttrs, foundReadErrSpan, foundWarnLog bool
	for _, sp := range spans {
		attrs := collectOtlpAttrs(sp["attributes"])
		if sp["name"] == "llm.chat" && attrs["llm.response"] == "Handled missing file." {
			foundLLMAttrs = true
		}
		if sp["name"] == "tool.Read" && attrs["tool.error"] == "ENOENT: no such file" && attrs["tool.line_range"] == "10-29" {
			foundReadErrSpan = true
		}
	}
	for _, rec := range logs {
		sev, _ := rec["severityText"].(string)
		bodyMap, _ := rec["body"].(map[string]any)
		msg, _ := bodyMap["stringValue"].(string)
		if sev == "warn" && strings.Contains(msg, "⚠️ Read failed: ENOENT: no such file") {
			foundWarnLog = true
		}
		if sev == "error" {
			t.Fatalf("unexpected error log for recoverable tool error: %s", msg)
		}
	}
	if !foundLLMAttrs || !foundReadErrSpan || !foundWarnLog {
		t.Fatalf("missing expected claude telemetry: llm=%v readErr=%v warn=%v", foundLLMAttrs, foundReadErrSpan, foundWarnLog)
	}
}
