#!/usr/bin/env bash
# Runs ON the EC2 box. Invoked by .github/workflows/deploy.yml over SSH,
# or by hand: ssh neopoke ~/neopoke/deploy/deploy.sh
set -euo pipefail

REPO_DIR="${REPO_DIR:-$HOME/neopoke}"
BRANCH="${BRANCH:-main}"
COMPOSE="docker compose -f $REPO_DIR/deploy/docker-compose.yml"

cd "$REPO_DIR"
# Update the checkout, then re-exec this script from the fresh checkout so a
# changed deploy.sh takes effect now, not on the next deploy (bash buffers the
# running script; editing it underneath is undefined).
if [ "${1:-}" != "--updated" ]; then
  git fetch --quiet origin "$BRANCH"
  git reset --hard --quiet "origin/$BRANCH"
  exec "$REPO_DIR/deploy/deploy.sh" --updated
fi
export GIT_SHA
GIT_SHA="$(git rev-parse --short HEAD)"
echo "deploying $GIT_SHA"
# Tell the watchdog to stand down while we restart things.
mkdir -p "$HOME/.neopoke" && touch "$HOME/.neopoke/.deploying"
trap 'rm -f "$HOME/.neopoke/.deploying"' EXIT

$COMPOSE up -d --build --remove-orphans

# Browser sidecar (python): sync its venv from the lockfile.
if command -v "$HOME/.local/bin/uv" >/dev/null 2>&1; then
  (cd "$REPO_DIR/apps/browser" && "$HOME/.local/bin/uv" sync --frozen -q) || { echo "browser sidecar uv sync failed" >&2; exit 1; }
  echo "browser sidecar deps synced"
fi

# Scheduler scripts are versioned in the repo; the scheduler only runs executables under ~/.neopoke/scripts.
mkdir -p "$HOME/.neopoke/scripts" && cp "$REPO_DIR"/deploy/scripts/* "$HOME/.neopoke/scripts/" && chmod +x "$HOME/.neopoke/scripts"/* && echo "scheduler scripts installed"

# Log rotation for ~/.neopoke/*.log (services append; copytruncate keeps handles valid).
sudo cp "$REPO_DIR/deploy/logrotate.conf" /etc/logrotate.d/neopoke

# systemd units are versioned in the repo; install them so the box never drifts.
# Chrome holds logged-in sessions (session cookies die with the process), so it is
# only restarted when its unit file actually changed.
CHROME_CHANGED=0
if ! cmp -s "$REPO_DIR/deploy/systemd/neopoke-chrome.service" /etc/systemd/system/neopoke-chrome.service; then CHROME_CHANGED=1; fi
sudo cp "$REPO_DIR"/deploy/systemd/*.service "$REPO_DIR"/deploy/systemd/*.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now neopoke-watch.timer >/dev/null 2>&1 || true
sudo systemctl enable neopoke-chrome >/dev/null 2>&1 || true
if [ "$CHROME_CHANGED" = "1" ] || [ "$(systemctl is-active neopoke-chrome)" != "active" ]; then
  sudo systemctl restart neopoke-chrome && echo "restarted neopoke-chrome (unit changed or was down)"
else
  echo "neopoke-chrome left running (sessions preserved)"
fi
for u in neopoke-textshim neopoke-browser; do
  sudo systemctl enable "$u" >/dev/null 2>&1 || true
  sudo systemctl restart "$u" && echo "restarted $u"
done

# Drain: a restart kills running workers (they'd be marked failed), so wait for
# active tasks to finish first, up to 15 minutes. A worker that pushed this very
# commit gets to file its report before the daemon it lives in is restarted.
for i in $(seq 1 90); do
  # Only genuinely running workers hold a deploy; queued ones haven't started and
  # blocked ones are waiting on Hanz (possibly forever).
  ACTIVE=$(curl -fsS -m 3 "http://127.0.0.1:7331/tasks?active=1" 2>/dev/null | python3 -c "import json,sys; print(sum(1 for t in json.load(sys.stdin) if t['status']=='running'))" 2>/dev/null || echo 0)
  [ "$ACTIVE" = "0" ] && break
  [ "$i" -eq 1 ] && echo "waiting for $ACTIVE active task(s) before restarting the daemon..."
  sleep 10
done

# Graceful restart of the daemon (SIGTERM -> shutdown handler), then gate on it.
sudo systemctl enable neopoke >/dev/null 2>&1 || true
sudo systemctl restart neopoke && echo "restarted neopoke daemon"
for i in $(seq 1 30); do
  if [ "$(systemctl is-active neopoke)" = "active" ] && curl -fsS -m 3 http://127.0.0.1:7331/health >/dev/null 2>&1; then
    echo "neopoke daemon healthy"
    break
  fi
  if [ "$i" -eq 30 ]; then
    echo "neopoke daemon did not become healthy after restart" >&2
    sudo journalctl -u neopoke --no-pager -n 10 >&2
    tail -n 30 "$HOME/.neopoke/daemon.log" >&2
    exit 1
  fi
  sleep 2
done

# Gate on the browser sidecar too (it restarts under systemd; give it 40s).
for i in $(seq 1 20); do
  if [ "$(systemctl is-active neopoke-browser)" = "active" ] && curl -fsS -m 3 http://127.0.0.1:7332/health >/dev/null 2>&1; then
    echo "browser sidecar healthy"; break
  fi
  if [ "$i" -eq 20 ]; then echo "browser sidecar did not become healthy" >&2; tail -n 20 "$HOME/.neopoke/browser.log" >&2; exit 1; fi
  sleep 2
done

# Wait for the agent to report healthy.
for i in $(seq 1 30); do
  if curl -fsS http://127.0.0.1:3000/health 2>/dev/null | grep -q "\"sha\":\"$GIT_SHA\""; then
    echo "healthy at $GIT_SHA"
    docker image prune -f >/dev/null
    exit 0
  fi
  sleep 2
done

echo "agent did not become healthy at $GIT_SHA" >&2
$COMPOSE logs --tail=50 agent >&2
exit 1
