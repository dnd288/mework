package telemetry

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func handleClaudeAssistantEvent(
	ctx context.Context,
	ev map[string]any,
	now time.Time,
	lastTurnStart *time.Time,
	pendingTools map[string]pendingTool,
	assistantTexts *[]string,
	tracker *RunTracker,
) {
	msg, _ := ev["message"].(map[string]any)
	if msg == nil {
		return
	}

	model, _ := msg["model"].(string)
	usage := msg["usage"]
	tokens := extractUsageTokens(usage)
	inputTokens, outputTokens := extractInputOutputTokens(usage)
	thinkTok, cacheReadTok := extractExtraUsageTokens(usage)

	contentList, _ := msg["content"].([]any)
	var turnTexts []string
	var turnThinkings []string
	var turnToolCalls []string
	for _, rawBlock := range contentList {
		block, _ := rawBlock.(map[string]any)
		if block == nil {
			continue
		}
		switch blockType, _ := block["type"].(string); blockType {
		case "text":
			if text, _ := block["text"].(string); strings.TrimSpace(text) != "" {
				turnTexts = append(turnTexts, strings.TrimSpace(text))
			}
		case "thinking":
			if thinking, _ := block["thinking"].(string); strings.TrimSpace(thinking) != "" {
				turnThinkings = append(turnThinkings, strings.TrimSpace(thinking))
			}
		case "tool_use":
			toolName, _ := block["name"].(string)
			if toolName == "" {
				toolName = "unknown"
			}
			if summary := formatToolSummary(toolName, block["input"]); summary != "" {
				turnToolCalls = append(turnToolCalls, fmt.Sprintf("%s: %s", toolName, summary))
			} else {
				turnToolCalls = append(turnToolCalls, toolName)
			}
		}
	}

	llmAttrs := map[string]any{
		"gen_ai.system": "anthropic",
	}
	if model != "" {
		llmAttrs["gen_ai.request.model"] = model
	}
	if inputTokens > 0 {
		llmAttrs["gen_ai.usage.input_tokens"] = inputTokens
	}
	if outputTokens > 0 {
		llmAttrs["gen_ai.usage.output_tokens"] = outputTokens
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
	if len(turnTexts) > 0 {
		llmAttrs["llm.response"] = truncate(strings.Join(turnTexts, "\n\n"), 4000)
	}
	if len(turnThinkings) > 0 {
		llmAttrs["llm.thinking"] = truncate(strings.Join(turnThinkings, "\n\n"), 2000)
	}
	if len(turnToolCalls) > 0 {
		llmAttrs["llm.tool_calls"] = truncate(strings.Join(turnToolCalls, " | "), 1000)
	}

	if tracker != nil {
		tracker.RecordSpan(ctx, "llm.chat", SpanTypeLLM, *lastTurnStart, now, llmAttrs, nil)
		if tokens > 0 {
			tracker.AddTokensAndCost(tokens, 0)
		}
	}
	*lastTurnStart = now

	for _, rawBlock := range contentList {
		block, _ := rawBlock.(map[string]any)
		if block == nil {
			continue
		}
		blockType, _ := block["type"].(string)
		switch blockType {
		case "text":
			text, _ := block["text"].(string)
			if strings.TrimSpace(text) != "" {
				*assistantTexts = append(*assistantTexts, text)
				if tracker != nil {
					tracker.Log(ctx, "info", "💬 "+truncate(strings.TrimSpace(text), 2000), "", map[string]any{
						"block.type": "text",
						"model":      model,
					})
				}
			}
		case "thinking":
			thinking, _ := block["thinking"].(string)
			if strings.TrimSpace(thinking) != "" && tracker != nil {
				tracker.Log(ctx, "debug", "💭 "+truncate(strings.TrimSpace(thinking), 1000), "", map[string]any{
					"block.type": "thinking",
				})
			}
		case "tool_use":
			toolID, _ := block["id"].(string)
			toolName, _ := block["name"].(string)
			if toolName == "" {
				toolName = "unknown"
			}
			input := block["input"]
			if toolID == "" {
				toolID = fmt.Sprintf("tool-%d", time.Now().UnixNano())
			}
			pendingTools[toolID] = pendingTool{
				id:        toolID,
				name:      toolName,
				startTime: time.Now(),
				input:     input,
			}
			if tracker != nil {
				summary := formatToolSummary(toolName, input)
				attrs := extractToolAttrs(toolName, input)
				attrs["tool.id"] = toolID
				attrs["tool.name"] = toolName
				attrs["tool.input"] = stringifyCompact(input, 2000)
				msg := fmt.Sprintf("🔧 %s", toolName)
				if summary != "" {
					msg = fmt.Sprintf("🔧 %s: %s", toolName, summary)
				}
				tracker.Log(ctx, "info", msg, "", attrs)
			}
		}
	}
}

func handleClaudeUserEvent(
	ctx context.Context,
	ev map[string]any,
	now time.Time,
	lastTurnStart *time.Time,
	pendingTools map[string]pendingTool,
	tracker *RunTracker,
) {
	msg, _ := ev["message"].(map[string]any)
	if msg == nil {
		return
	}
	contentList, _ := msg["content"].([]any)
	for _, rawBlock := range contentList {
		block, _ := rawBlock.(map[string]any)
		if block == nil {
			continue
		}
		blockType, _ := block["type"].(string)
		if blockType != "tool_result" {
			continue
		}

		toolID, _ := block["tool_use_id"].(string)
		isErr, _ := block["is_error"].(bool)
		resultContent := block["content"]

		pt, ok := pendingTools[toolID]
		if ok {
			delete(pendingTools, toolID)
		} else {
			pt = pendingTool{
				id:        toolID,
				name:      "unknown",
				startTime: now.Add(-15 * time.Millisecond),
			}
		}

		outputPreview := stringifyCompact(resultContent, 4000)
		attrs := extractToolAttrs(pt.name, pt.input)
		attrs["tool.id"] = toolID
		attrs["tool.name"] = pt.name
		attrs["tool.input"] = stringifyCompact(pt.input, 2000)
		attrs["tool.output"] = outputPreview

		var spanErr error
		if isErr {
			if outputPreview != "" {
				attrs["tool.error"] = truncate(outputPreview, 1000)
			}
			spanErr = fmt.Errorf("tool %s error: %s", pt.name, truncate(outputPreview, 200))
			if tracker != nil {
				warnMsg := fmt.Sprintf("⚠️ %s failed: %s", pt.name, truncate(outputPreview, 300))
				tracker.Log(ctx, "warn", warnMsg, "", attrs)
			}
		}

		if tracker != nil {
			tracker.RecordSpan(ctx, "tool."+pt.name, SpanTypeTool, pt.startTime, now, attrs, spanErr)
		}
	}
	*lastTurnStart = time.Now()
}
