#!/usr/bin/env bash
# The daemon opens fix tasks for every other error (apps/agent/internal/incidents), but
# it can't when it is the thing that's down. Then the watchdog runs this: it starts the
# durable.agent setting's coding agent itself, in a Rex window next to the durable
# tasks', with the evidence.
# Runs as neo (sudoers lets neo drive ubuntu's Rex). At most once per 6 hours.
set -uo pipefail
STATE="$HOME/.neopoke"
STAMP="$STATE/.autofix-daemon"
rex() { sudo -n -u ubuntu /usr/bin/rex "$@" --autostart=false -S /run/neopoke-rex/server.sock; }
SESSION=neopoke-agent
WINDOW=autofix-daemon
REPO_CLONE="${NEOPOKE_AUTOFIX_CWD:-/home/ubuntu/projects/neopoke}"
WHY="${1:-the daemon is unhealthy}"

if [ -f "$STAMP" ] && [ $(( $(date +%s) - $(stat -c %Y "$STAMP") )) -lt 21600 ]; then
  echo "autofix already started in the last 6h"; exit 0
fi
rex session inspect "$SESSION" --json >/dev/null 2>&1 || rex new "$SESSION" --window home --json >/dev/null || exit 1
if rex window ls -s "$SESSION" --json | python3 -c 'import json, sys; sys.exit(0 if any(w.get("label") == sys.argv[1] for w in json.load(sys.stdin)["windows"]) else 1)' "$WINDOW"; then
  echo "autofix window already open"; exit 0
fi

PROMPT=/tmp/neopoke-autofix-daemon.txt
{
  echo "Auto-fix: the neopoke daemon is down ($WHY)."
  echo
  echo "The watchdog started you because the daemon itself cannot open fix tasks while it is down. Get it running again, and fix the cause."
  echo
  echo "Evidence:"
  echo "- systemctl status neopoke: $(systemctl is-active neopoke 2>&1), restarts: $(systemctl show neopoke -p NRestarts --value 2>&1)"
  echo "- last lines of /home/neo/.neopoke/daemon.log:"
  tail -n 60 "$STATE/daemon.log" 2>&1 | cut -c1-300
  echo
  echo "How to work:"
  echo "- The repo is $REPO_CLONE. Start from a clean main: git fetch origin && git checkout main && git reset --hard origin/main. Never edit /opt/neopoke, the deployed checkout."
  echo "- Read docs/OPERATIONS.md first. The daemon is Go (apps/agent/cmd/neopoke, apps/agent/internal), built on the box by deploy/deploy.sh into /opt/neopoke/bin/neopoke."
  echo "- More evidence: sudo journalctl -u neopoke -n 100; sudo tail -n 300 /home/neo/.neopoke/daemon.log."
  echo "- If a code change broke it, fix it (or revert the bad commit) with a test, run gofmt -l ., go vet ./... and go test -race ./... in apps/agent, commit with a conventional message and push to main; CI deploys. If it is the box (disk full, a service, a credential), fix that directly with sudo, and say what you did."
  echo "- Confirm it is healthy at the end: systemctl is-active neopoke and curl -fsS http://127.0.0.1:7331/health."
} > "$PROMPT"
chmod 644 "$PROMPT"

AGENT=$(python3 -c 'import json, sqlite3, sys
try:
    row = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True).execute("select value from settings where key = ?", ("durable.agent",)).fetchone()
    print(json.loads(row[0]) if row else "claude")
except Exception:
    print("claude")' "$STATE/neopoke.db")
case "$AGENT" in
  codex) RUN="codex --dangerously-bypass-approvals-and-sandbox -c check_for_update_on_startup=false" ;;
  opencode) RUN="opencode --auto --prompt" ;;
  *) AGENT=claude RUN="claude --dangerously-skip-permissions" ;;
esac

rex window new -s "$SESSION" "$WINDOW" -c "$REPO_CLONE" --focus=false --keep-open -- sh -c "$RUN \"\$(cat $PROMPT)\"" >/dev/null || exit 1
touch "$STAMP"
echo "started $AGENT in Rex window $SESSION:$WINDOW"
