#!/usr/bin/env bash
# Post an alert to Hanz's Matrix room using the bot token directly.
# Independent of the daemon, so it works when the daemon is the thing that's broken.
# Usage: alert.sh "<message>" [--force]   (rate-limited to one alert per 30 min unless --force)
set -euo pipefail
MSG="${1:?message required}"; FORCE="${2:-}"
CFG="$HOME/.neopoke/matrix.json"
ROOM="${NEOPOKE_ALERT_ROOM:-}"
STAMP="$HOME/.neopoke/.last-alert"
[ -f "$CFG" ] || { echo "no $CFG" >&2; exit 1; }
[ -n "$ROOM" ] || { echo "NEOPOKE_ALERT_ROOM not set" >&2; exit 1; }
if [ "$FORCE" != "--force" ] && [ -f "$STAMP" ] && [ $(( $(date +%s) - $(stat -c %Y "$STAMP") )) -lt 1800 ]; then
  echo "alert suppressed (rate limit)"; exit 0
fi
HS=$(python3 -c "import json;print(json.load(open('$CFG'))['homeserver'])")
TOK=$(python3 -c "import json;print(json.load(open('$CFG'))['accessToken'])")
BODY=$(python3 -c "import json,sys;print(json.dumps({'msgtype':'m.notice','body':sys.argv[1]}))" "$MSG")
ROOM_ENC=$(python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1],safe=''))" "$ROOM")
curl -fsS -X PUT "$HS/_matrix/client/v3/rooms/$ROOM_ENC/send/m.room.message/$(cat /proc/sys/kernel/random/uuid)" \
  -H "authorization: Bearer $TOK" -H 'content-type: application/json' -d "$BODY" >/dev/null
touch "$STAMP"; echo "alert sent"
