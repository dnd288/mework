#!/usr/bin/env bash
# design-system/tokens.css is imported directly by web/src/styles/index.css.
# Rebuild the embedded React/Vite bundle after editing design-system/tokens.css.
set -euo pipefail
cd "$(dirname "$0")/.."

echo "design-system/tokens.css is imported directly by web/src/styles/index.css."
if [ -d web/node_modules ]; then
  pnpm --dir web build
else
  echo "Skipping web build (web/node_modules not installed; run: pnpm --dir web install && pnpm --dir web build)."
fi
