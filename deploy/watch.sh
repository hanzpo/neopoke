#!/usr/bin/env bash
# Watchdog, run by neopoke-watch.timer every 2 minutes.
# Unhealthy = service not active, or restart counter climbing, or API not answering.
# Two strikes before alerting (a single bad check is usually a restart in
# progress), skips entirely during a deploy, alerts once (rate-limited) while
# unhealthy, and once on recovery.
set -uo pipefail
DEPLOYING="$HOME/.neopoke/.deploying"
if [ -f "$DEPLOYING" ] && [ $(( $(date +%s) - $(stat -c %Y "$DEPLOYING") )) -lt 900 ]; then
  echo "deploy in progress; skipping"; exit 0
fi
STATE="$HOME/.neopoke/.watch-state"      # "ok" or "bad"
RESTARTS_FILE="$HOME/.neopoke/.watch-restarts"
ALERT="${NEOPOKE_REPO:-/opt/neopoke}/deploy/alert.sh"
active=$(systemctl is-active neopoke 2>/dev/null || echo unknown)
restarts=$(systemctl show neopoke -p NRestarts --value 2>/dev/null || echo 0)
prev_restarts=$(cat "$RESTARTS_FILE" 2>/dev/null || echo 0); echo "$restarts" > "$RESTARTS_FILE"
api=$(curl -fsS -m 5 http://127.0.0.1:7331/health 2>/dev/null || echo "")
prev=$(cat "$STATE" 2>/dev/null || echo ok)

problems=()
[ "$active" = "active" ] || problems+=("service is '$active'")
[ "$restarts" -gt "$prev_restarts" ] && problems+=("restarted $((restarts - prev_restarts))x in the last 2 min (total $restarts)")
[ -n "$api" ] || problems+=("task API not answering")
rex_active=$(systemctl is-active neopoke-rex 2>/dev/null || echo unknown)
[ "$rex_active" = "active" ] || problems+=("Rex server is '$rex_active'")

if [ ${#problems[@]} -gt 0 ]; then
  if [ "$prev" = "ok" ]; then
    echo "suspect" > "$STATE"; echo "suspect: $(IFS='; '; echo "${problems[*]}")"; exit 0   # strike one, no alert
  fi
  echo "bad" > "$STATE"
  tail=$(tail -n 6 "$HOME/.neopoke/daemon.log" 2>/dev/null | cut -c1-200 | sed 's/^/  /')
  "$ALERT" "⚠️ neo daemon unhealthy on $(hostname): $(IFS='; '; echo "${problems[*]}")
last log lines:
$tail
check: journalctl -u neopoke -n 20"
  # Nothing is left unhandled: with the daemon down, the watchdog starts the fix itself.
  if out=$("${NEOPOKE_REPO:-/opt/neopoke}/deploy/autofix-daemon.sh" "$(IFS='; '; echo "${problems[*]}")" 2>&1); then
    case "$out" in started*) "$ALERT" "🔧 Started a coding agent in Rex (neopoke-agent:autofix-daemon) to get the daemon back up." --force ;; esac
  else
    "$ALERT" "⚠️ Couldn't start an auto-fix for the daemon: $out" --force
  fi
else
  if [ "$prev" = "bad" ]; then
    "$ALERT" "✅ neo daemon healthy again on $(hostname) (active, API answering)." --force
  fi
  echo "ok" > "$STATE"
fi
