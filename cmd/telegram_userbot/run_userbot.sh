#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

# Extract only Telegram bot vars from .env without clobbering runtime PINTEREST_* env vars
if [ -f .env ]; then
  if [ -z "${TELEGRAM_BOT_TOKEN:-}" ]; then
    TELEGRAM_BOT_TOKEN="$(grep -E '^TELEGRAM_BOT_TOKEN=' .env | head -n1 | cut -d= -f2- | tr -d '"' | tr -d "'" || true)"
    export TELEGRAM_BOT_TOKEN
  fi
  if [ -z "${TELEGRAM_BOT_USERNAME:-}" ]; then
    TELEGRAM_BOT_USERNAME="$(grep -E '^TELEGRAM_BOT_USERNAME=' .env | head -n1 | cut -d= -f2- | tr -d '"' | tr -d "'" || true)"
    export TELEGRAM_BOT_USERNAME
  fi
fi

export TG_SESSION_PATH="${TG_SESSION_PATH:-/home/lennox/tdata_session}"
export TELEGRAM_BRIDGE_ADDR="${TELEGRAM_BRIDGE_ADDR:-127.0.0.1:8787}"

GO_BIN="/tmp/go-toolchain/go/bin/go"
if [ ! -x "$GO_BIN" ]; then
  GO_BIN="go"
fi

"$GO_BIN" build -o /tmp/tg_bridge ./cmd/telegram_bridge
/tmp/tg_bridge &
BRIDGE_PID=$!

BOT_PID=""
if [ -n "${TELEGRAM_BOT_TOKEN:-}" ]; then
  "$GO_BIN" build -o /tmp/tg_bot ./cmd/telegram
  /tmp/tg_bot &
  BOT_PID=$!
fi

cleanup() {
  kill "$BRIDGE_PID" 2>/dev/null || true
  [ -n "$BOT_PID" ] && kill "$BOT_PID" 2>/dev/null || true
}
trap cleanup EXIT

sleep 1
python3 cmd/telegram_userbot/userbot.py
