#!/usr/bin/env bash
# Runs ON the EC2 box as ubuntu (CI ssh user). All repo work happens as the `neo`
# service user in /opt/neopoke; state lives in /home/neo/.neopoke.
# Invoked by .github/workflows/deploy.yml, or by hand: ssh neopoke /opt/neopoke/deploy/deploy.sh
set -euo pipefail

REPO_DIR="${REPO_DIR:-/opt/neopoke}"
STATE_DIR="${STATE_DIR:-/home/neo/.neopoke}"
BRANCH="${BRANCH:-main}"
AS_NEO="sudo -u neo -H env HOME=/home/neo PATH=/usr/local/bin:/usr/bin:/bin"
COMPOSE="docker compose -f $REPO_DIR/deploy/docker-compose.yml"

# Update the checkout (as neo), then re-exec this script from the fresh checkout
# so a changed deploy.sh takes effect now (bash buffers the running script).
if [ "${1:-}" != "--updated" ]; then
  # Mark the deploy before the checkout changes: from here until the restart, the running
  # daemon's scripts may point at files that are gone, and that is not an incident.
  sudo -u neo mkdir -p "$STATE_DIR" && sudo -u neo touch "$STATE_DIR/.deploying"
  $AS_NEO git -C "$REPO_DIR" fetch --quiet origin "$BRANCH"
  $AS_NEO git -C "$REPO_DIR" reset --hard --quiet "origin/$BRANCH"
  exec "$REPO_DIR/deploy/deploy.sh" --updated
fi
export GIT_SHA
GIT_SHA="$($AS_NEO git -C "$REPO_DIR" rev-parse --short HEAD)"
echo "deploying $GIT_SHA"
# Tell the watchdog to stand down while we restart things.
sudo -u neo mkdir -p "$STATE_DIR" && sudo -u neo touch "$STATE_DIR/.deploying"
trap 'sudo -u neo rm -f "$STATE_DIR/.deploying"' EXIT

sudo chmod -R o+rX "$REPO_DIR"
$COMPOSE up -d --build --remove-orphans

# Node deps (host: pi loads the router and the manager/worker extensions) and the browser sidecar venv, as neo.
$AS_NEO bash -c "cd $REPO_DIR && pnpm install --frozen-lockfile -s" || { echo "pnpm install failed" >&2; exit 1; }
$AS_NEO bash -c "cd $REPO_DIR/apps/browser && /usr/local/bin/uv sync --frozen -q" || { echo "browser sidecar uv sync failed" >&2; exit 1; }
echo "deps synced"

"$REPO_DIR/deploy/install-go.sh"
# The daemon, text shim and recipes are one Go binary, built here as neo. Built to a temp
# name and renamed, so the running daemon keeps its binary until the restart below.
$AS_NEO bash -c "cd $REPO_DIR/apps/agent && mkdir -p $REPO_DIR/bin && CGO_ENABLED=0 /usr/local/go/bin/go build -trimpath -ldflags '-X main.sha=$GIT_SHA' -o $REPO_DIR/bin/neopoke.new ./cmd/neopoke && mv $REPO_DIR/bin/neopoke.new $REPO_DIR/bin/neopoke" || { echo "go build failed" >&2; exit 1; }
echo "built bin/neopoke"

# Scheduler scripts are versioned in the repo; the scheduler only runs executables under the state scripts dir.
sudo -u neo mkdir -p "$STATE_DIR/scripts" && sudo cp "$REPO_DIR"/deploy/scripts/* "$STATE_DIR/scripts/" && sudo chown neo:neopoke "$STATE_DIR"/scripts/* && sudo chmod 755 "$STATE_DIR"/scripts/* && echo "scheduler scripts installed"

# Log rotation.
sudo cp "$REPO_DIR/deploy/logrotate.conf" /etc/logrotate.d/neopoke

# systemd units are versioned in the repo; install them so the box never drifts.
# Chrome holds logged-in sessions (session cookies die with the process), so it is
# only restarted when its unit file actually changed.
CHROME_CHANGED=0
if ! cmp -s "$REPO_DIR/deploy/systemd/neopoke-chrome.service" /etc/systemd/system/neopoke-chrome.service; then CHROME_CHANGED=1; fi
# Same for Rex: restarting it would kill every durable task's agent session.
if ! /usr/bin/rex server --help >/dev/null 2>&1; then
  curl -fsSL https://pkgs.superlogical.com/rex/install.sh | sh && echo "installed rex"
fi
# Ubuntu ships an unrelated Perl "rex" with a higher version, and unattended-upgrades swaps it in.
printf 'Package: rex\nPin: origin pkgs.superlogical.com\nPin-Priority: 1001\n\nPackage: rex\nPin: release o=Ubuntu\nPin-Priority: -1\n' | sudo tee /etc/apt/preferences.d/rex >/dev/null
echo 'Unattended-Upgrade::Package-Blacklist { "rex"; };' | sudo tee /etc/apt/apt.conf.d/52neopoke-rex >/dev/null
REX_UNITS="neopoke-rex"
REX_CHANGED=""
for u in $REX_UNITS; do
  cmp -s "$REPO_DIR/deploy/systemd/$u.service" "/etc/systemd/system/$u.service" || REX_CHANGED="$REX_CHANGED $u"
done
# sudoers: the daemon may run pi as neo-worker, and drive ubuntu's Rex for durable tasks.
# umask_override: workers create group-readable files (artifacts) the daemon can deliver.
# The rex rule is effectively ubuntu's shell (durable tasks run their coding agent as ubuntu);
# accepted by Hanz 2026-10-05 (see the security model in docs/ARCHITECTURE.md).
printf 'Defaults:neo umask_override, umask=0007\nneo ALL=(neo-worker) NOPASSWD:SETENV: /usr/local/bin/pi\nneo ALL=(ubuntu) NOPASSWD: /usr/bin/rex, /usr/bin/cat\n' | sudo tee /etc/sudoers.d/neopoke.new >/dev/null
sudo chmod 440 /etc/sudoers.d/neopoke.new
sudo visudo -cf /etc/sudoers.d/neopoke.new >/dev/null && sudo mv /etc/sudoers.d/neopoke.new /etc/sudoers.d/neopoke
for old in neopoke-tmux neopoke-rex-cloud; do
  if [ -f "/etc/systemd/system/$old.service" ]; then
    sudo systemctl disable --now "$old" >/dev/null 2>&1 || true
    sudo rm -f "/etc/systemd/system/$old.service" && echo "removed $old"
  fi
done
sudo cp "$REPO_DIR"/deploy/systemd/*.service "$REPO_DIR"/deploy/systemd/*.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now neopoke-watch.timer >/dev/null 2>&1 || true
sudo systemctl enable neopoke-chrome >/dev/null 2>&1 || true
if [ "$CHROME_CHANGED" = "1" ] || [ "$(systemctl is-active neopoke-chrome)" != "active" ]; then
  sudo systemctl restart neopoke-chrome && echo "restarted neopoke-chrome (unit changed or was down)"
else
  echo "neopoke-chrome left running (sessions preserved)"
fi
for u in $REX_UNITS; do
  sudo systemctl enable "$u" >/dev/null 2>&1 || true
  case " $REX_CHANGED " in *" $u "*) changed=1 ;; *) changed=0 ;; esac
  if [ "$changed" = "1" ] || [ "$(systemctl is-active "$u")" != "active" ]; then
    sudo systemctl restart "$u" && echo "restarted $u (unit changed or was down)"
  else
    echo "$u left running (durable tasks preserved)"
  fi
done
# Neko: the Chrome Hanz drives from the board over WebRTC, which the job filler also uses
# (CDP on 9223). Its passwords are made once; the tailnet address is refreshed each deploy.
NEKO_ENV=/home/neo/.neopoke/secrets/neko.env
if ! sudo test -f "$NEKO_ENV"; then
  PW=$(openssl rand -hex 16); ADMIN=$(openssl rand -hex 16)
  printf 'NEKO_USER_PASSWORD=%s\nNEKO_ADMIN_PASSWORD=%s\n' "$PW" "$ADMIN" | sudo -u neo tee "$NEKO_ENV" >/dev/null
  sudo chmod 600 "$NEKO_ENV"
fi
TS_IP=$(tailscale ip -4 2>/dev/null | head -1)
sudo -u neo python3 - "$NEKO_ENV" "$TS_IP" <<'PY'
import sys
path, ip = sys.argv[1], sys.argv[2]
kv = dict(l.split("=", 1) for l in open(path).read().split("\n") if "=" in l)
kv.update({
  "NEKO_SERVER_BIND": "127.0.0.1:8080", "NEKO_SERVER_PROXY": "true",
  "NEKO_WEBRTC_EPR": "52000-52100", "NEKO_WEBRTC_ICELITE": "true", "NEKO_WEBRTC_NAT1TO1": ip,
  "NEKO_MEMBER_PROVIDER": "multiuser", "NEKO_SESSION_IMPLICIT_HOSTING": "true",
  "NEKO_MEMBER_MULTIUSER_USER_PASSWORD": kv["NEKO_USER_PASSWORD"], "NEKO_MEMBER_MULTIUSER_ADMIN_PASSWORD": kv["NEKO_ADMIN_PASSWORD"],
  "NEKO_DESKTOP_SCREEN": "1920x1080@30",
})
open(path, "w").write("".join(f"{k}={v}\n" for k, v in kv.items()))
PY
sudo install -d -o 1000 -g 1000 /home/neo/.neopoke/neko-profile
sudo docker pull -q ghcr.io/m1k1o/neko/google-chrome:latest >/dev/null && echo "pulled neko"
sudo systemctl enable neopoke-neko >/dev/null 2>&1 || true
if ! cmp -s "$REPO_DIR/deploy/systemd/neopoke-neko.service" /tmp/neopoke-neko.last 2>/dev/null || [ "$(systemctl is-active neopoke-neko)" != "active" ]; then
  sudo systemctl restart neopoke-neko && echo "restarted neopoke-neko"
fi
cp "$REPO_DIR/deploy/systemd/neopoke-neko.service" /tmp/neopoke-neko.last
sudo tailscale serve --bg --https=8443 http://127.0.0.1:8080 >/dev/null && echo "neko on the tailnet at :8443"
# Miniflux: the board's Reader, with its own Postgres. Passwords are made once.
MINIFLUX_ENV=$STATE_DIR/secrets/miniflux.env
if ! sudo test -f "$MINIFLUX_ENV"; then
  printf 'POSTGRES_PASSWORD=%s\nMINIFLUX_PASSWORD=%s\n' "$(openssl rand -hex 16)" "$(openssl rand -hex 16)" | sudo -u neo tee "$MINIFLUX_ENV" >/dev/null
  sudo chmod 600 "$MINIFLUX_ENV"
fi
TS_NAME=$(tailscale status --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["Self"]["DNSName"].rstrip("."))')
sudo sed -i '/^BASE_URL=/d' "$MINIFLUX_ENV"
echo "BASE_URL=https://$TS_NAME:8444/" | sudo tee -a "$MINIFLUX_ENV" >/dev/null
sudo docker compose --env-file "$MINIFLUX_ENV" -f "$REPO_DIR/deploy/miniflux/compose.yml" up -d --pull always --quiet-pull
sudo tailscale serve --bg --https=8444 http://127.0.0.1:8081 >/dev/null && echo "miniflux on the tailnet at :8444"
for i in $(seq 1 30); do
  if curl -fsS -m 3 http://127.0.0.1:8081/healthcheck >/dev/null 2>&1; then echo "miniflux healthy"; break; fi
  if [ "$i" -eq 30 ]; then echo "miniflux did not become healthy" >&2; sudo docker compose --env-file "$MINIFLUX_ENV" -f "$REPO_DIR/deploy/miniflux/compose.yml" logs --tail=30 >&2; exit 1; fi
  sleep 2
done
for u in neopoke-textshim neopoke-browser; do
  sudo systemctl enable "$u" >/dev/null 2>&1 || true
  sudo systemctl restart "$u" && echo "restarted $u"
done
# The notes vault syncs on its own; only (re)start it when it's set up and not running.
if [ -x /usr/local/bin/nsync ] && [ -d /home/neo/vault ]; then
  sudo systemctl enable neopoke-nsync >/dev/null 2>&1 || true
  [ "$(systemctl is-active neopoke-nsync)" = "active" ] || { sudo systemctl restart neopoke-nsync && echo "started neopoke-nsync"; }
fi

# Drain: only genuinely running ephemeral workers hold a deploy (queued haven't started, blocked
# wait on Hanz, durable tasks live in Rex and survive the restart).
for i in $(seq 1 90); do
  TOKEN=$(sudo -u neo cat "$STATE_DIR/.api-token" 2>/dev/null || true)
  ACTIVE=$(curl -fsS -m 3 -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:7331/tasks?active=1" 2>/dev/null | python3 -c "import json,sys; print(sum(1 for t in json.load(sys.stdin) if t['status']=='running' and t.get('kind','ephemeral')=='ephemeral'))" 2>/dev/null || echo 0)
  [ "$ACTIVE" = "0" ] && break
  [ "$i" -eq 1 ] && echo "waiting for $ACTIVE active task(s) before restarting the daemon..."
  sleep 10
done

# Graceful restart of the daemon (SIGTERM -> shutdown handler), then gate on it.
sudo systemctl enable neopoke >/dev/null 2>&1 || true
sudo systemctl restart neopoke && echo "restarted neopoke daemon"
for i in $(seq 1 30); do
  if [ "$(systemctl is-active neopoke)" = "active" ] && curl -fsS -m 3 http://127.0.0.1:7331/health >/dev/null 2>&1; then
    echo "neopoke daemon healthy"; break
  fi
  if [ "$i" -eq 30 ]; then
    echo "neopoke daemon did not become healthy after restart" >&2
    sudo journalctl -u neopoke --no-pager -n 10 >&2
    sudo tail -n 30 "$STATE_DIR/daemon.log" >&2
    exit 1
  fi
  sleep 2
done

# Gate on the browser sidecar too (it restarts under systemd; give it 40s).
for i in $(seq 1 20); do
  if [ "$(systemctl is-active neopoke-browser)" = "active" ] && curl -fsS -m 3 http://127.0.0.1:7332/health >/dev/null 2>&1; then
    echo "browser sidecar healthy"; break
  fi
  if [ "$i" -eq 20 ]; then echo "browser sidecar did not become healthy" >&2; sudo tail -n 20 "$STATE_DIR/browser.log" >&2; exit 1; fi
  sleep 2
done

# Wait for the docker agent image to report healthy.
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
