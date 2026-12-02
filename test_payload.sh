#!/usr/bin/env bash
set -euo pipefail

PORT="${HTTP_PORT:-8080}"
URL="http://localhost:${PORT}/api/v1/webhook"

REPO_DIR="${1:-$(pwd)}"
BRANCH="${2:-HEAD}"
PR_NUM="${3:-12}"

echo "=== Gửi webhook kích hoạt pipeline pr_review ==="
curl -s -X POST "$URL" \
  -H "Content-Type: application/json" \
  -d '{
    "source": "mezon",
    "channel_id": "ch_general_demo",
    "message_id": "msg_123",
    "pipeline": "pr_review",
    "data": {
      "project": "demo-app",
      "repo_path": "'"$REPO_DIR"'",
      "pr_number": '"$PR_NUM"',
      "branch": "'"$BRANCH"'"
    }
  }' | jq . || cat

echo ""
echo "=== Kiểm tra /health ==="
curl -s "http://localhost:${PORT}/health" | jq . || cat
echo ""
