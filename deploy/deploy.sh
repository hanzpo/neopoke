#!/usr/bin/env bash
# Runs ON the EC2 box. Invoked by .github/workflows/deploy.yml over SSH,
# or by hand: ssh neopoke ~/neopoke/deploy/deploy.sh
set -euo pipefail

REPO_DIR="${REPO_DIR:-$HOME/neopoke}"
BRANCH="${BRANCH:-main}"
COMPOSE="docker compose -f $REPO_DIR/deploy/docker-compose.yml"

cd "$REPO_DIR"
git fetch --quiet origin "$BRANCH"
git reset --hard --quiet "origin/$BRANCH"
export GIT_SHA
GIT_SHA="$(git rev-parse --short HEAD)"
echo "deploying $GIT_SHA"

$COMPOSE up -d --build --remove-orphans

# The daemon runs from this checkout under systemd; pick up the new code.
if systemctl list-unit-files neopoke.service >/dev/null 2>&1 && systemctl is-enabled neopoke >/dev/null 2>&1; then
  sudo systemctl restart neopoke && echo "restarted neopoke daemon"
fi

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
