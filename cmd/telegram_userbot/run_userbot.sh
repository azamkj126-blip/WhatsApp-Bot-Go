#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."

if [ -f .env ]; then
  set -a
  # shellcheck disable=SC1091
  . ./.env
  set +a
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
trap 'kill "$BRIDGE_PID" 2>/dev/null || true' EXIT

sleep 1
python3 cmd/telegram_userbot/userbot.py
