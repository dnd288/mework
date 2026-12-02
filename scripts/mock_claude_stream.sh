#!/usr/bin/env bash
# Mock coding agent that emits Claude Code stream-json events in real time
# so you can test Mework + Blazo observability without spending API tokens.

set -e

echo '{"type":"system","subtype":"init","session_id":"sess-demo-1","model":"claude-sonnet-4-20250514"}'
sleep 0.3

echo '{"type":"assistant","message":{"model":"claude-sonnet-4-20250514","role":"assistant","content":[{"type":"thinking","thinking":"Inspecting repository git status and recent commits"},{"type":"tool_use","id":"toolu_01","name":"Bash","input":{"command":"git log -n 3 --oneline"}}],"usage":{"input_tokens":150,"output_tokens":45}}}'
sleep 0.4

GIT_LOG=$(git log -n 3 --oneline 2>/dev/null | tr '\n' ' ' | sed 's/"/\\"/g' || echo "initial commit")
echo "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":[{\"type\":\"tool_result\",\"tool_use_id\":\"toolu_01\",\"content\":\"${GIT_LOG}\",\"is_error\":false}]}}"
sleep 0.3

echo '{"type":"assistant","message":{"model":"claude-sonnet-4-20250514","role":"assistant","content":[{"type":"tool_use","id":"toolu_02","name":"Read","input":{"file_path":"cmd/daemon/main.go"}}],"usage":{"input_tokens":220,"output_tokens":38}}}'
sleep 0.4

echo '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_02","content":"package main ...","is_error":false}]}}'
sleep 0.3

echo '{"type":"assistant","message":{"model":"claude-sonnet-4-20250514","role":"assistant","content":[{"type":"text","text":"### Báo cáo Review PR\n- **Cấu trúc code**: Rõ ràng, tuân thủ Go standard layout.\n- **Bảo mật**: Không phát hiện hardcode secret.\n- **Đề xuất**: Bổ sung thêm metric timeout khi chạy git worktree." ,"type":"text"}],"usage":{"input_tokens":310,"output_tokens":95}}}'
sleep 0.2

echo '{"type":"result","subtype":"success","is_error":false,"duration_ms":1900,"num_turns":3,"result":"### Báo cáo Review PR\n- **Cấu trúc code**: Rõ ràng, tuân thủ Go standard layout.\n- **Bảo mật**: Không phát hiện hardcode secret.\n- **Đề xuất**: Bổ sung thêm metric timeout khi chạy git worktree.","total_cost_usd":0.0038,"usage":{"input_tokens":680,"output_tokens":178}}'
