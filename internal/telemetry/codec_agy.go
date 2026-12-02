package telemetry

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func handleAgyStepUpdate(
	ctx context.Context,
	ev map[string]any,
	now time.Time,
	lastTurnStart *time.Time,
	pendingTools map[string]pendingTool,
	agyTextBuf *strings.Builder,
	agyThinkingBuf *strings.Builder,
	assistantTexts *[]string,
	tracker *RunTracker,
) {
	step, _ := ev["step_update"].(map[string]any)
	if step == nil {
		return
	}
	stepType, _ := step["step_type"].(string)
	state, _ := step["state"].(string)
	stepIdx, _ := asInt(step["step_index"])
	stepKey := fmt.Sprintf("agy-step-%d", stepIdx)

	switch stepType {
	case "agent_response":
		if delta, ok := step["text_delta"].(string); ok && delta != "" {
			agyTextBuf.WriteString(delta)
		}
		if tDelta, ok := step["thinking_delta"].(string); ok && tDelta != "" {
			agyThinkingBuf.WriteString(tDelta)
		} else if tDelta, ok := step["thought_delta"].(string); ok && tDelta != "" {
			agyThinkingBuf.WriteString(tDelta)
		}
		if state == "DONE" {
			txt := strings.TrimSpace(agyTextBuf.String())
			thinking := strings.TrimSpace(agyThinkingBuf.String())

			usage := step["usage"]
			tokens := extractUsageTokens(usage)
			inTok, outTok := extractInputOutputTokens(usage)
			thinkTok, cacheReadTok := extractExtraUsageTokens(usage)
			llmAttrs := map[string]any{
				"gen_ai.system": "antigravity",
			}
			if inTok > 0 {
				llmAttrs["gen_ai.usage.input_tokens"] = inTok
			}
			if outTok > 0 {
				llmAttrs["gen_ai.usage.output_tokens"] = outTok
			}
			if thinkTok > 0 {
				llmAttrs["gen_ai.usage.thinking_tokens"] = thinkTok
			}
			if cacheReadTok > 0 {
				llmAttrs["gen_ai.usage.cache_read_tokens"] = cacheReadTok
			}
			if tokens > 0 {
				llmAttrs["gen_ai.usage.total_tokens"] = tokens
			}
			if txt != "" {
				llmAttrs["llm.response"] = truncate(txt, 4000)
			}
			if thinking != "" {
				llmAttrs["llm.thinking"] = truncate(thinking, 2000)
			}

			if tracker != nil {
				tracker.RecordSpan(ctx, "llm.chat", SpanTypeLLM, *lastTurnStart, now, llmAttrs, nil)
				if tokens > 0 {
					tracker.AddTokensAndCost(tokens, 0)
				}
			}
			if thinking != "" {
				if tracker != nil {
					tracker.Log(ctx, "debug", "💭 "+truncate(thinking, 1000), "", map[string]any{
						"step_index": stepIdx,
						"block.type": "thinking",
					})
				}
				agyThinkingBuf.Reset()
			}
			if txt != "" {
				*assistantTexts = append(*assistantTexts, txt)
				if tracker != nil {
					tracker.Log(ctx, "info", "💬 "+truncate(txt, 2000), "", map[string]any{
						"step_index": stepIdx,
						"block.type": "text",
					})
				}
				agyTextBuf.Reset()
			}
			*lastTurnStart = now
		}

	case "tool":
		toolName, _ := step["tool_name"].(string)
		toolInfo, _ := step["tool_info"].(map[string]any)
		if toolName == "" && toolInfo != nil {
			toolName, _ = toolInfo["name"].(string)
		}
		if toolName == "" {
			toolName = "unknown"
		}
		var params any
		var output any
		if toolInfo != nil {
			params = toolInfo["parameters"]
			output = toolInfo["output"]
		}
		if state == "ACTIVE" {
			pendingTools[stepKey] = pendingTool{
				id:        stepKey,
				name:      toolName,
				startTime: now,
				input:     params,
			}
			if tracker != nil {
				summary := formatToolSummary(toolName, params)
				attrs := extractToolAttrs(toolName, params)
				attrs["tool.name"] = toolName
				attrs["tool.input"] = stringifyCompact(params, 2000)
				msg := fmt.Sprintf("🔧 %s", toolName)
				if summary != "" {
					msg = fmt.Sprintf("🔧 %s: %s", toolName, summary)
				}
				tracker.Log(ctx, "info", msg, "", attrs)
			}
		} else if state == "DONE" || state == "ERROR" || state == "FAILED" {
			pt, ok := pendingTools[stepKey]
			if ok {
				delete(pendingTools, stepKey)
			} else {
				pt = pendingTool{
					id:        stepKey,
					name:      toolName,
					startTime: now.Add(-15 * time.Millisecond),
					input:     params,
				}
			}
			effectiveInput := pt.input
			if effectiveInput == nil {
				effectiveInput = params
			}
			attrs := extractToolAttrs(toolName, effectiveInput)
			attrs["tool.name"] = toolName
			attrs["tool.input"] = stringifyCompact(effectiveInput, 2000)
			attrs["tool.output"] = stringifyCompact(output, 4000)

			var spanErr error
			if state == "ERROR" || state == "FAILED" {
				errText := extractAgyToolError(step, toolInfo)
				if errText != "" {
					attrs["tool.error"] = truncate(errText, 1000)
				}
				summary := formatToolSummary(toolName, effectiveInput)
				if summary != "" && errText != "" {
					spanErr = fmt.Errorf("tool %s (%s) failed: %s", toolName, summary, errText)
				} else if errText != "" {
					spanErr = fmt.Errorf("tool %s failed: %s", toolName, errText)
				} else {
					spanErr = fmt.Errorf("tool %s failed", toolName)
				}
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
			*lastTurnStart = now
		}
	}
}

func extractAgyToolError(step map[string]any, toolInfo map[string]any) string {
	if toolInfo != nil {
		if msg := extractErrorValue(toolInfo["error"]); msg != "" {
			return msg
		}
	}
	if step != nil {
		if msg := extractErrorValue(step["error"]); msg != "" {
			return msg
		}
	}
	if toolInfo != nil {
		if out := stringifyCompact(toolInfo["output"], 500); out != "" {
			return out
		}
	}
	return ""
}
