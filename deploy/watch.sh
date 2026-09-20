#!/usr/bin/env bash
# Watchdog, run by neopoke-watch.timer every 2 minutes.
# Unhealthy = service not active, or restart counter climbing, or API not answering.
# Alerts once (rate-limited) while unhealthy, and once on recovery.
set -uo pipefail
STATE="$HOME/.neopoke/.watch-state"      # "ok" or "bad"
RESTARTS_FILE="$HOME/.neopoke/.watch-restarts"
ALERT="$HOME/neopoke/deploy/alert.sh"
active=$(systemctl is-active neopoke 2>/dev/null || echo unknown)
restarts=$(systemctl show neopoke -p NRestarts --value 2>/dev/null || echo 0)
prev_restarts=$(cat "$RESTARTS_FILE" 2>/dev/null || echo 0); echo "$restarts" > "$RESTARTS_FILE"
api=$(curl -fsS -m 5 http://127.0.0.1:7331/health 2>/dev/null || echo "")
prev=$(cat "$STATE" 2>/dev/null || echo ok)

problems=()
[ "$active" = "active" ] || problems+=("service is '$active'")
[ "$restarts" -gt "$prev_restarts" ] && problems+=("restarted $((restarts - prev_restarts))x in the last 2 min (total $restarts)")
[ -n "$api" ] || problems+=("task API not answering")

if [ ${#problems[@]} -gt 0 ]; then
  echo "bad" > "$STATE"
  tail=$(tail -n 6 "$HOME/.neopoke/daemon.log" 2>/dev/null | cut -c1-200 | sed 's/^/  /')
  "$ALERT" "⚠️ neo daemon unhealthy on $(hostname): $(IFS='; '; echo "${problems[*]}")
last log lines:
$tail
check: journalctl -u neopoke -n 20"
else
  if [ "$prev" = "bad" ]; then
    echo "ok" > "$STATE"
    "$ALERT" "✅ neo daemon healthy again on $(hostname) (active, API answering)." --force
  fi
  echo "ok" > "$STATE"
fi
