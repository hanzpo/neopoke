#!/usr/bin/env bash
# One-time (idempotent) provisioning of the privilege split on the box.
# Run as ubuntu (sudo-capable). Creates:
#   neo         service user: daemon, sidecar, shim, manager sessions, secrets, git
#   neo-worker  worker sessions only, spawned by the daemon via sudo, no secrets
#   neopoke     group shared by both (pi auth dir, workspace)
# Layout: /opt/neopoke (checkout, owned by neo), /home/neo/.neopoke (state),
#         /home/neo/.pi/agent (pi dir shared with neo-worker via group).
set -euo pipefail

NEO_HOME=/home/neo
WORKER_HOME=/home/neo-worker
REPO=/opt/neopoke
STATE=$NEO_HOME/.neopoke
PI_DIR=$NEO_HOME/.pi/agent
OLD_STATE=/home/ubuntu/.neopoke
OLD_PI=/home/ubuntu/.pi/agent

echo "== users and group"
getent group neopoke >/dev/null || sudo groupadd neopoke
id neo >/dev/null 2>&1 || sudo useradd -m -d "$NEO_HOME" -s /bin/bash -G neopoke neo
id neo-worker >/dev/null 2>&1 || sudo useradd -m -d "$WORKER_HOME" -s /bin/bash -G neopoke neo-worker
sudo usermod -aG neopoke ubuntu
sudo chmod 750 "$NEO_HOME" "$WORKER_HOME"
sudo chgrp neopoke "$NEO_HOME"

echo "== sudoers: daemon may run pi as neo-worker, and drive ubuntu's tmux for durable tasks"
# umask_override: workers create group-readable files (artifacts) the daemon can deliver.
# The tmux rule is effectively ubuntu's shell (durable tasks run their coding agent as ubuntu);
# accepted by Hanz 2026-10-05 (see the security model in docs/ARCHITECTURE.md).
printf 'Defaults:neo umask_override, umask=0007\nneo ALL=(neo-worker) NOPASSWD:SETENV: /usr/local/bin/pi\nneo ALL=(ubuntu) NOPASSWD: /usr/bin/tmux, /usr/bin/cat\n' | sudo tee /etc/sudoers.d/neopoke >/dev/null
sudo chmod 440 /etc/sudoers.d/neopoke
sudo visudo -cf /etc/sudoers.d/neopoke >/dev/null

echo "== github cli auth for both users (needed for self-improvement pushes)"
if [ -f /home/ubuntu/.config/gh/hosts.yml ]; then
  for u in neo neo-worker; do
    H=$(getent passwd "$u" | cut -d: -f6)
    sudo mkdir -p "$H/.config/gh" && sudo cp /home/ubuntu/.config/gh/hosts.yml "$H/.config/gh/hosts.yml"
    sudo chown "$u:$u" "$H/.config" && sudo chown -R "$u:$u" "$H/.config/gh" && sudo chmod 600 "$H/.config/gh/hosts.yml"
    sudo -u "$u" -H git config --global credential."https://github.com".helper '!/usr/bin/gh auth git-credential'
    sudo -u "$u" -H git config --global user.name neo
    sudo -u "$u" -H git config --global user.email neo@hanzpo.com
  done
fi

echo "== checkout at $REPO (owned by neo, world-readable; https + gh credentials so neo can push)"
if [ ! -d "$REPO/.git" ]; then
  sudo mkdir -p "$REPO" && sudo chown neo:neopoke "$REPO"
  sudo -u neo -H git clone -q https://github.com/hanzpo/neopoke.git "$REPO"
fi
sudo chmod -R o+rX "$REPO"

echo "== tools for neo: go, uv, pnpm deps"
# A C compiler, only so fix tasks can run `go test -race` (the race detector needs cgo).
# The daemon itself is still built with CGO_ENABLED=0 (deploy.sh).
command -v gcc >/dev/null || { sudo apt-get update -q && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -q gcc libc6-dev; }
"$REPO/deploy/install-go.sh"
[ -x /usr/local/bin/uv ] || sudo cp /home/ubuntu/.local/bin/uv /usr/local/bin/uv
sudo -u neo -H bash -c "cd $REPO && pnpm install --frozen-lockfile -s"
# Durable tasks can run Codex or OpenCode as well as Claude Code; each still needs its
# own login as ubuntu (codex login --device-auth, opencode auth login).
sudo -u ubuntu -i bash -lc "npm i -g --prefix ~/.local --silent @openai/codex@0.165.0 @opencode/cli@2.2.0"
sudo -u neo -H bash -c "cd $REPO/apps/browser && /usr/local/bin/uv sync --frozen -q"

echo "== state: migrate $OLD_STATE -> $STATE"
if [ -d "$OLD_STATE" ] && [ ! -f "$STATE/.migrated" ]; then
  sudo systemctl stop neopoke neopoke-browser neopoke-textshim neopoke-chrome 2>/dev/null || true
  sudo mkdir -p "$STATE"
  sudo rsync -a "$OLD_STATE/" "$STATE/"
  sudo touch "$STATE/.migrated"
fi
sudo mkdir -p "$STATE/secrets" "$STATE/workspace" "$STATE/scripts" "$STATE/shots"
sudo chown -R neo:neopoke "$STATE"
sudo chmod 710 "$STATE"   # workers may traverse to workspace/, not list state
sudo chmod 700 "$STATE/secrets" "$STATE/chrome-profile" 2>/dev/null || true
sudo find "$STATE" -maxdepth 1 -type f -exec chmod 600 {} \;
# workers own the workspace; group setgid so the daemon can read artifacts
sudo chown -R neo-worker:neopoke "$STATE/workspace"
sudo chmod 2775 "$STATE/workspace"
sudo find "$STATE/workspace" -type d -exec chmod g+rwxs {} \;
sudo chmod 755 "$STATE/scripts"

echo "== pi dir shared by neo and neo-worker: $PI_DIR"
if [ -d "$OLD_PI" ] && [ ! -d "$PI_DIR" ]; then
  sudo mkdir -p "$NEO_HOME/.pi"
  sudo rsync -a "$OLD_PI/" "$PI_DIR/"
fi
sudo mkdir -p "$PI_DIR/extensions"
printf 'export { default } from "%s/packages/router/src/index.ts";\n' "$REPO" | sudo tee "$PI_DIR/extensions/neopoke-router.ts" >/dev/null
sudo chown -R neo:neopoke "$NEO_HOME/.pi"
sudo chmod 2770 "$NEO_HOME/.pi"
sudo find "$NEO_HOME/.pi" -type d -exec chmod 2770 {} \;
sudo find "$NEO_HOME/.pi" -type f -exec chmod 660 {} \;
# neo-worker's own pi dir is just a pointer (env sets PI_CODING_AGENT_DIR); give it a HOME it can write
sudo -u neo-worker mkdir -p "$WORKER_HOME/.config"

echo "== logrotate path"
sudo sed -i "s|/home/ubuntu/.neopoke|$STATE|" /etc/logrotate.d/neopoke 2>/dev/null || true

echo "provisioned. next: install units from $REPO/deploy/systemd and start them (deploy.sh does this)."
