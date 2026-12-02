package telemetry

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
)

// BuildAgentCommandArgs returns the CLI arguments for spawning the coding agent.
// When streamJSON is true, it enables real-time JSON event streaming for known
// agent CLIs (agy, claude, pi) so each LLM turn and tool call can be observed live.
func BuildAgentCommandArgs(agentBin string, prompt string, streamJSON bool) []string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(agentBin)))
	isClaude := base == "claude" || strings.HasPrefix(base, "claude")
	isAgy := base == "agy" || strings.HasPrefix(base, "agy") || strings.Contains(base, "antigravity")

	if !streamJSON {
		if isClaude || isAgy {
			return []string{"-p", prompt, "--dangerously-skip-permissions"}
		}
		return []string{"-p", prompt}
	}

	switch {
	case isAgy:
		return []string{"-p", prompt, "--dangerously-skip-permissions", "--output-format", "stream-json"}
	case isClaude:
		return []string{"-p", prompt, "--dangerously-skip-permissions", "--output-format", "stream-json", "--verbose"}
	case base == "pi" || strings.HasPrefix(base, "pi"):
		return []string{"-p", "--mode", "json", prompt}
	default:
		return []string{"-p", prompt}
	}
}

type pendingTool struct {
	id        string
	name      string
	startTime time.Time
	input     any
}

// ProcessAgentStream reads stdout from the agent process line-by-line, emits
// real-time OTLP spans & logs to Blazo via RunTracker, and returns the final
// human-readable agent output.
func ProcessAgentStream(ctx context.Context, r io.Reader, tracker *RunTracker) (string, error) {
	scanner := bufio.NewScanner(r)
	// Allow up to 8MB per line for large tool results or code diffs.
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 8*1024*1024)

	pendingTools := make(map[string]pendingTool)
	lastTurnStart := time.Now()

	var assistantTexts []string
	var agyTextBuf strings.Builder
	var agyThinkingBuf strings.Builder
	var finalResult string
	var plainLines []string
	var streamErr error

	for scanner.Scan() {
		rawLine := scanner.Text()
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			plainLines = append(plainLines, rawLine)
			continue
		}

		if !strings.HasPrefix(trimmed, "{") {
			plainLines = append(plainLines, rawLine)
			if tracker != nil {
				tracker.Log(ctx, "debug", truncate(trimmed, 500), "", nil)
			}
			continue
		}

		var ev map[string]any
		if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
			plainLines = append(plainLines, rawLine)
			continue
		}

		evType, _ := ev["type"].(string)
		if evType == "" {
			evType, _ = ev["event"].(string)
		}
		now := time.Now()

		switch evType {
		// AGY CLI stream-json events:
		case "init":
			convID, _ := ev["conversation_id"].(string)
			initMap, _ := ev["init"].(map[string]any)
			permMode, _ := initMap["permission_mode"].(string)
			if tracker != nil {
				tracker.Log(ctx, "info", fmt.Sprintf("AGY session initialized (conversation_id=%s, mode=%s)", convID, permMode), "", map[string]any{
					"conversation_id": convID,
					"permission_mode": permMode,
				})
			}
			lastTurnStart = now

		case "step_update":
			handleAgyStepUpdate(ctx, ev, now, &lastTurnStart, pendingTools, &agyTextBuf, &agyThinkingBuf, &assistantTexts, tracker)

		case "system":
			subtype, _ := ev["subtype"].(string)
			model, _ := ev["model"].(string)
			sessionID, _ := ev["session_id"].(string)
			if tracker != nil {
				tracker.Log(ctx, "info", fmt.Sprintf("Agent system event: %s (model=%s)", subtype, model), "", map[string]any{
					"subtype":    subtype,
					"model":      model,
					"session_id": sessionID,
				})
			}
			lastTurnStart = now

		case "assistant":
			handleClaudeAssistantEvent(ctx, ev, now, &lastTurnStart, pendingTools, &assistantTexts, tracker)

		case "user":
			handleClaudeUserEvent(ctx, ev, now, &lastTurnStart, pendingTools, tracker)

		case "result":
			if resMap, ok := ev["result"].(map[string]any); ok {
				// AGY result event: {"event":"result","result":{"status":"SUCCESS","response":"...","usage":{...}}}
				if respStr, ok := resMap["response"].(string); ok && strings.TrimSpace(respStr) != "" {
					finalResult = strings.TrimSpace(respStr)
				}
				totalTokens := extractUsageTokens(resMap["usage"])
				if tracker != nil && totalTokens > 0 {
					tracker.SetTokensAndCost(totalTokens, 0)
				}
				status, _ := resMap["status"].(string)
				if status != "" && status != "SUCCESS" && status != "DONE" {
					errMsg, _ := resMap["error"].(string)
					if errMsg == "" {
						errMsg = finalResult
					}
					if errMsg == "" {
						errMsg = fmt.Sprintf("agy reported status %s", status)
					}
					streamErr = fmt.Errorf("%s", errMsg)
					if tracker != nil {
						tracker.Log(ctx, "error", errMsg, "", map[string]any{"event": "result", "status": status})
					}
				}
				break
			}
			if resStr, ok := ev["result"].(string); ok && resStr != "" {
				finalResult = resStr
			}
			cost, _ := asFloat(ev["total_cost_usd"])
			totalTokens := extractUsageTokens(ev["usage"])
			if tracker != nil {
				if totalTokens > 0 || cost > 0 {
					tracker.SetTokensAndCost(totalTokens, cost)
				} else if cost > 0 {
					tracker.AddTokensAndCost(0, cost)
				}
			}
			isErr, _ := ev["is_error"].(bool)
			if isErr {
				errMsg := finalResult
				if errMsg == "" {
					errMsg = "agent reported error in result event"
				}
				streamErr = fmt.Errorf("%s", errMsg)
				if tracker != nil {
					tracker.Log(ctx, "error", errMsg, "", map[string]any{"event": "result"})
				}
			}

		// Pi CLI JSON stream events:
		case "turn_start":
			lastTurnStart = now

		case "tool_execution_start":
			toolID, _ := ev["toolCallId"].(string)
			toolName, _ := ev["toolName"].(string)
			if toolName == "" {
				toolName = "unknown"
			}
			args := ev["args"]
			if toolID != "" {
				pendingTools[toolID] = pendingTool{
					id:        toolID,
					name:      toolName,
					startTime: now,
					input:     args,
				}
			}
			if tracker != nil {
				summary := formatToolSummary(toolName, args)
				attrs := extractToolAttrs(toolName, args)
				attrs["tool.name"] = toolName
				attrs["tool.input"] = stringifyCompact(args, 2000)
				msg := fmt.Sprintf("🔧 %s", toolName)
				if summary != "" {
					msg = fmt.Sprintf("🔧 %s: %s", toolName, summary)
				}
				tracker.Log(ctx, "info", msg, "", attrs)
			}

		case "tool_execution_end":
			toolID, _ := ev["toolCallId"].(string)
			toolName, _ := ev["toolName"].(string)
			isErr, _ := ev["isError"].(bool)
			resultVal := ev["result"]

			pt, ok := pendingTools[toolID]
			if ok {
				delete(pendingTools, toolID)
				if toolName == "" {
					toolName = pt.name
				}
			} else {
				pt = pendingTool{
					id:        toolID,
					name:      toolName,
					startTime: now.Add(-10 * time.Millisecond),
				}
			}
			if toolName == "" {
				toolName = "unknown"
			}

			attrs := extractToolAttrs(toolName, pt.input)
			attrs["tool.name"] = toolName
			attrs["tool.input"] = stringifyCompact(pt.input, 2000)
			outputStr := stringifyCompact(resultVal, 4000)
			attrs["tool.output"] = outputStr

			var spanErr error
			if isErr {
				errText := stringifyCompact(resultVal, 1000)
				if errText != "" {
					attrs["tool.error"] = errText
				}
				spanErr = fmt.Errorf("tool %s failed: %s", toolName, truncate(errText, 200))
				if tracker != nil {
					warnMsg := fmt.Sprintf("⚠️ %s failed", toolName)
					if errText != "" {
						warnMsg = fmt.Sprintf("⚠️ %s failed: %s", toolName, truncate(errText, 300))
					}
					tracker.Log(ctx, "warn", warnMsg, "", attrs)
				}
			}
			if tracker != nil {
				tracker.RecordSpan(ctx, "tool."+toolName, SpanTypeTool, pt.startTime, now, attrs, spanErr)
			}
			lastTurnStart = time.Now()

		case "message_end":
			handlePiMessageEnd(ctx, ev, now, &lastTurnStart, &assistantTexts, tracker)
		}
	}

	// Flush any unclosed pending tools if stream ended abruptly.
	now := time.Now()
	for id, pt := range pendingTools {
		delete(pendingTools, id)
		if tracker != nil {
			attrs := extractToolAttrs(pt.name, pt.input)
			attrs["tool.name"] = pt.name
			attrs["tool.input"] = stringifyCompact(pt.input, 2000)
			tracker.RecordSpan(ctx, "tool."+pt.name, SpanTypeTool, pt.startTime, now, attrs, nil)
		}
	}

	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read agent stream: %w", err)
	}

	if agyTextBuf.Len() > 0 {
		if txt := strings.TrimSpace(agyTextBuf.String()); txt != "" {
			assistantTexts = append(assistantTexts, txt)
		}
	}

	if finalResult != "" {
		return finalResult, streamErr
	}
	if len(assistantTexts) > 0 {
		return strings.Join(assistantTexts, "\n\n"), streamErr
	}
	return strings.Join(plainLines, "\n"), streamErr
}
