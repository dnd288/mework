#!/usr/bin/env bash
set -e

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BUN_BIN="${BUN_BIN:-$(command -v bun || echo "$HOME/.local/share/mise/installs/bun/latest/bin/bun")}"

echo "[1/3] Configuring Tailscale HTTPS Serve..."
tailscale serve --bg --https=443 http://127.0.0.1:8080

echo "[2/3] Building Mework Daemon..."
cd "$ROOT_DIR"
go build -o ./mework ./cmd/daemon

echo "[3/3] Tailscale Serve Status:"
tailscale serve status
