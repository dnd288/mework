#!/usr/bin/env bash
set -e

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BLAZO_DIR="${ROOT_DIR}/blazo"
BUN_BIN="${BUN_BIN:-$(command -v bun || echo "$HOME/.local/share/mise/installs/bun/latest/bin/bun")}"

if [ ! -d "$BLAZO_DIR" ]; then
  echo "[Blazo] Cloning agentblazo/blazo into ${BLAZO_DIR}..."
  git clone --depth 1 https://github.com/agentblazo/blazo.git "$BLAZO_DIR"
  (cd "$BLAZO_DIR" && "$BUN_BIN" install)
fi

cd "$BLAZO_DIR"
CMD="${1:-watch}"
shift || true

exec "$BUN_BIN" apps/cli/src/index.ts "$CMD" "$@"
