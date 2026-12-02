package telemetry

import (
	"encoding/json"
	"fmt"
	"strings"
)

func formatToolSummary(toolName string, input any) string {
	m, ok := input.(map[string]any)
	if !ok || len(m) == 0 {
		return stringifyCompact(input, 160)
	}
	lower := strings.ToLower(toolName)

	switch lower {
	case "run_command", "bash", "execute_command", "shell":
		if cmd := firstString(m, "CommandLine", "command", "cmd"); cmd != "" {
			collapsed := strings.Join(strings.Fields(cmd), " ")
			return truncate("$ "+collapsed, 200)
		}
	case "read_file", "view_file", "read":
		if p := firstString(m, "Path", "file_path", "path", "AbsolutePath", "TargetFile"); p != "" {
			if lr := extractLineRange(m); lr != "" {
				return truncate(fmt.Sprintf("%s:%s", p, lr), 200)
			}
			return truncate(p, 200)
		}
	case "write_file", "write_to_file", "edit_file", "replace_file_content", "multi_replace_file_content", "write", "edit", "multiedit", "sed_file":
		if p := firstString(m, "Path", "TargetFile", "file_path", "path"); p != "" {
			return truncate(p, 200)
		}
	case "grep_search", "grep", "find_by_name", "glob", "list_dir", "ls", "search_web":
		q := firstString(m, "Query", "pattern", "query", "Pattern")
		sp := firstString(m, "SearchPath", "path", "DirectoryPath", "SearchDirectory")
		if q != "" && sp != "" {
			return truncate(fmt.Sprintf("%s in %s", q, sp), 200)
		}
		if q != "" {
			return truncate(q, 200)
		}
		if sp != "" {
			return truncate(sp, 200)
		}
	case "call_mcp_tool":
		srv := firstString(m, "ServerName", "server_name", "server")
		tname := firstString(m, "ToolName", "tool_name", "tool")
		argsStr := stringifyCompact(m["Arguments"], 100)
		if srv != "" || tname != "" {
			target := strings.Trim(srv+"/"+tname, "/")
			if argsStr != "" {
				return truncate(fmt.Sprintf("%s(%s)", target, argsStr), 200)
			}
			return truncate(target, 200)
		}
	case "exit_plan_mode":
		if plan := firstString(m, "plan", "Plan"); plan != "" {
			for _, line := range strings.Split(plan, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					return truncate(trimmed, 200)
				}
			}
		}
	case "invoke_subagent":
		role := firstString(m, "Role", "role")
		typeName := firstString(m, "TypeName", "type_name")
		if role != "" && typeName != "" {
			return truncate(fmt.Sprintf("%s (%s)", role, typeName), 200)
		}
		if role != "" {
			return truncate(role, 200)
		}
		if prompt := firstString(m, "Prompt", "prompt"); prompt != "" {
			return truncate(strings.Join(strings.Fields(prompt), " "), 200)
		}
	}

	return stringifyCompact(input, 160)
}

func extractToolAttrs(toolName string, input any) map[string]any {
	attrs := map[string]any{}
	if summary := formatToolSummary(toolName, input); summary != "" {
		attrs["tool.summary"] = summary
	}
	m, ok := input.(map[string]any)
	if !ok || len(m) == 0 {
		return attrs
	}

	if cmd := firstString(m, "CommandLine", "command", "cmd"); cmd != "" {
		attrs["tool.command"] = truncate(cmd, 1000)
	}
	if p := firstString(m, "Path", "TargetFile", "file_path", "path", "AbsolutePath", "SearchPath", "DirectoryPath"); p != "" {
		attrs["tool.path"] = truncate(p, 500)
	}
	if lr := extractLineRange(m); lr != "" {
		attrs["tool.line_range"] = lr
	}
	if srv := firstString(m, "ServerName", "server_name", "server"); srv != "" {
		attrs["tool.mcp_server"] = srv
	}
	if tname := firstString(m, "ToolName", "tool_name", "tool"); tname != "" {
		attrs["tool.mcp_tool"] = tname
	}
	return attrs
}

func extractLineRange(m map[string]any) string {
	start, hasStart := asInt(m["StartLine"])
	end, hasEnd := asInt(m["EndLine"])
	if !hasStart {
		start, hasStart = asInt(m["offset"])
		if hasStart {
			if lim, hasLim := asInt(m["limit"]); hasLim && lim > 0 {
				end = start + lim - 1
				hasEnd = true
			}
		}
	}
	if hasStart && hasEnd && end >= start {
		return fmt.Sprintf("%d-%d", start, end)
	}
	if hasStart {
		return fmt.Sprintf("%d", start)
	}
	return ""
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func extractErrorValue(val any) string {
	if val == nil {
		return ""
	}
	switch e := val.(type) {
	case string:
		return strings.TrimSpace(e)
	case map[string]any:
		errType := firstString(e, "type", "code", "name")
		errMsg := firstString(e, "message", "error", "detail")
		if errType != "" && errMsg != "" {
			return fmt.Sprintf("%s: %s", errType, errMsg)
		}
		if errMsg != "" {
			return errMsg
		}
		return stringifyCompact(e, 500)
	default:
		return stringifyCompact(e, 500)
	}
}

func extractExtraUsageTokens(usageAny any) (thinkingTokens, cacheReadTokens int) {
	usage, ok := usageAny.(map[string]any)
	if !ok || usage == nil {
		return 0, 0
	}
	thinkingTokens, _ = asInt(usage["thinking_tokens"])
	cacheReadTokens, ok = asInt(usage["cache_read_tokens"])
	if !ok || cacheReadTokens == 0 {
		cacheReadTokens, _ = asInt(usage["cache_read_input_tokens"])
	}
	return thinkingTokens, cacheReadTokens
}

func extractUsageTokens(usageAny any) int {
	usage, ok := usageAny.(map[string]any)
	if !ok || usage == nil {
		return 0
	}
	if total, ok := asInt(usage["total_tokens"]); ok && total > 0 {
		return total
	}
	inTok, _ := asInt(usage["input_tokens"])
	outTok, _ := asInt(usage["output_tokens"])
	cacheRead, _ := asInt(usage["cache_read_input_tokens"])
	if cacheRead == 0 {
		cacheRead, _ = asInt(usage["cache_read_tokens"])
	}
	cacheCreate, _ := asInt(usage["cache_creation_input_tokens"])
	return inTok + outTok + cacheRead + cacheCreate
}

func extractInputOutputTokens(usageAny any) (int, int) {
	usage, ok := usageAny.(map[string]any)
	if !ok || usage == nil {
		return 0, 0
	}
	inTok, _ := asInt(usage["input_tokens"])
	outTok, _ := asInt(usage["output_tokens"])
	return inTok, outTok
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func stringifyCompact(v any, maxLen int) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return truncate(s, maxLen)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return truncate(fmt.Sprintf("%v", v), maxLen)
	}
	return truncate(string(b), maxLen)
}

func truncate(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	cut := maxLen
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut] + "..."
}
