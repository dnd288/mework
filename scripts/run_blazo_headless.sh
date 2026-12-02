#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BLAZO_DIR="${ROOT_DIR}/blazo"
BUN_BIN="${BUN_BIN:-$(command -v bun || echo "$HOME/.local/share/mise/installs/bun/latest/bin/bun")}"

export BLAZO_DB_PATH="${BLAZO_DB_PATH:-${BLAZO_DIR}/.blazo/blazo.db}"
export BLAZO_COLLECTOR_URL="${BLAZO_COLLECTOR_URL:-http://127.0.0.1:4318}"

cd "$BLAZO_DIR"
exec "$BUN_BIN" apps/collector/src/index.ts
