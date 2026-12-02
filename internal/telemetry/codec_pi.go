package telemetry

import (
	"context"
	"strings"
	"time"
)

func handlePiMessageEnd(
	ctx context.Context,
	ev map[string]any,
	now time.Time,
	lastTurnStart *time.Time,
	assistantTexts *[]string,
	tracker *RunTracker,
) {
	msg, _ := ev["message"].(map[string]any)
	if msg == nil {
		return
	}
	role, _ := msg["role"].(string)
	if role != "assistant" {
		return
	}

	model, _ := msg["model"].(string)
	usage, _ := msg["usage"].(map[string]any)
	tokens, _ := asInt(usage["totalTokens"])
	var cost float64
	if costMap, ok := usage["cost"].(map[string]any); ok {
		cost, _ = asFloat(costMap["total"])
	}

	contentList, _ := msg["content"].([]any)
	var turnTexts []string
	for _, rawBlock := range contentList {
		block, _ := rawBlock.(map[string]any)
		if block == nil {
			continue
		}
		if bType, _ := block["type"].(string); bType == "text" {
			if txt, _ := block["text"].(string); strings.TrimSpace(txt) != "" {
				turnTexts = append(turnTexts, strings.TrimSpace(txt))
			}
		}
	}

	if tracker != nil {
		attrs := map[string]any{}
		if model != "" {
			attrs["gen_ai.request.model"] = model
		}
		if tokens > 0 {
			attrs["gen_ai.usage.total_tokens"] = tokens
		}
		if len(turnTexts) > 0 {
			attrs["llm.response"] = truncate(strings.Join(turnTexts, "\n\n"), 4000)
		}
		tracker.RecordSpan(ctx, "llm.chat", SpanTypeLLM, *lastTurnStart, now, attrs, nil)
		tracker.AddTokensAndCost(tokens, cost)
	}
	*lastTurnStart = now

	for _, txt := range turnTexts {
		*assistantTexts = append(*assistantTexts, txt)
		if tracker != nil {
			tracker.Log(ctx, "info", "💬 "+truncate(txt, 2000), "", map[string]any{
				"block.type": "text",
				"model":      model,
			})
		}
	}
}
