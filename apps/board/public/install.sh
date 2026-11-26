#!/usr/bin/env bash
# Sets up an HQ cell on a fresh Ubuntu VM: pairs it with your hq.hanzpo.com account,
# installs neo and the tools its agents use, and starts it. Safe to run again.
#   curl -fsSL https://hq.hanzpo.com/install.sh | sudo bash -s <pairing code>
set -euo pipefail

HQ=https://hq.hanzpo.com
CODE=${1:-}
NEO_HOME=/home/neo
WORKER_HOME=/home/neo-worker
STATE=$NEO_HOME/.neopoke
PI_DIR=$NEO_HOME/.pi/agent
PI_VERSION=0.85.1
PNPM_VERSION=12.4.2

die() { echo "error: $*" >&2; exit 1; }
step() { echo "== $*"; }

[ "$(id -u)" = 0 ] || die "run it with sudo"
. /etc/os-release
[ "${ID:-}" = ubuntu ] || die "HQ cells run on Ubuntu"
export DEBIAN_FRONTEND=noninteractive

step "packages"
apt-get update -q
apt-get install -y -q curl ca-certificates jq rsync git gnupg sudo >/dev/null

mkdir -p /etc/neopoke
chmod 700 /etc/neopoke
echo "$HQ" > /etc/neopoke/hq
if [ ! -s /etc/neopoke/secret ]; then
  step "pairing"
  [ -n "$CODE" ] || die "pass the pairing code from the board: ... | sudo bash -s <code>"
  resp=$(curl -sS -X POST "$HQ/.cell/pair" -H "content-type: application/json" --data "{\"code\":\"$CODE\"}")
  secret=$(echo "$resp" | jq -r '.secret // empty')
  [ -n "$secret" ] || die "$(echo "$resp" | jq -r '.error // "pairing failed"')"
  echo "$secret" > /etc/neopoke/secret
  echo "$resp" | jq -r .email > /etc/neopoke/email
  chmod 600 /etc/neopoke/secret
fi
EMAIL=$(cat /etc/neopoke/email)
echo "paired with $EMAIL"

if [ ! -s "$STATE/.env" ]; then
  step "your details"
  read -r -p "Your first name: " NAME </dev/tty
  ZONE_GUESS=$(timedatectl show -p Timezone --value 2>/dev/null || echo UTC)
  read -r -p "Your time zone [$ZONE_GUESS]: " ZONE </dev/tty
  ZONE=${ZONE:-$ZONE_GUESS}
  [ -f "/usr/share/zoneinfo/$ZONE" ] || die "unknown time zone $ZONE (use a name like America/New_York)"
  read -r -p "Your GitHub username (for Projects): " GITHUB </dev/tty
  read -r -s -p "OpenCode Go API key (https://opencode.ai/auth): " OPENCODE </dev/tty; echo
  read -r -s -p "TypeSafe API key: " TYPESAFE </dev/tty; echo
  [ -n "$NAME" ] && [ -n "$GITHUB" ] && [ -n "$OPENCODE" ] && [ -n "$TYPESAFE" ] || die "all of these are needed"
fi

step "node, pnpm, pi"
if ! node --version 2>/dev/null | grep -q '^v26\.'; then
  curl -fsSL https://deb.nodesource.com/setup_26.x | bash - >/dev/null
  apt-get install -y -q nodejs >/dev/null
fi
npm i -g --prefix /usr/local --silent "pnpm@$PNPM_VERSION" "@earendil-works/pi-coding-agent@$PI_VERSION"

step "cloudflared"
if ! command -v cloudflared >/dev/null; then
  mkdir -p --mode=0755 /usr/share/keyrings
  curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg -o /usr/share/keyrings/cloudflare-main.gpg
  echo "deb [signed-by=/usr/share/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main" > /etc/apt/sources.list.d/cloudflared.list
  apt-get update -q && apt-get install -y -q cloudflared >/dev/null
fi

step "github cli"
if ! command -v gh >/dev/null; then
  curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg -o /usr/share/keyrings/githubcli-archive-keyring.gpg
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/github-cli.list
  apt-get update -q && apt-get install -y -q gh >/dev/null
fi

step "rex"
if ! /usr/bin/rex server --help >/dev/null 2>&1; then
  curl -fsSL https://pkgs.superlogical.com/rex/install.sh | sh
fi
printf 'Package: rex\nPin: origin pkgs.superlogical.com\nPin-Priority: 1001\n\nPackage: rex\nPin: release o=Ubuntu\nPin-Priority: -1\n' > /etc/apt/preferences.d/rex

step "users"
getent group neopoke >/dev/null || groupadd neopoke
id neo >/dev/null 2>&1 || useradd -m -d "$NEO_HOME" -s /bin/bash -G neopoke neo
id neo-worker >/dev/null 2>&1 || useradd -m -d "$WORKER_HOME" -s /bin/bash -G neopoke neo-worker
id ubuntu >/dev/null 2>&1 || useradd -m -s /bin/bash ubuntu
usermod -aG neopoke ubuntu
chmod 750 "$NEO_HOME" "$WORKER_HOME"
chgrp neopoke "$NEO_HOME"
sudo -u ubuntu -H mkdir -p /home/ubuntu/projects

step "claude code (for durable tasks)"
sudo -u ubuntu -i bash -lc "npm i -g --prefix ~/.local --silent @anthropic-ai/claude-code"

step "state"
mkdir -p "$STATE/secrets" "$STATE/workspace" "$STATE/scripts" "$NEO_HOME/vault"
if [ ! -s "$STATE/.env" ]; then
  umask 077
  cat > "$STATE/.env" <<ENV
NEOPOKE_OWNER_NAME=$NAME
NEOPOKE_TZ=$ZONE
NEOPOKE_GITHUB_OWNER=$GITHUB
NEOPOKE_BOARD_EMAILS=$EMAIL
OPENCODE_API_KEY=$OPENCODE
TYPESAFE_API_KEY=$TYPESAFE
ENV
  umask 022
fi
chown -R neo:neopoke "$STATE" "$NEO_HOME/vault"
chmod 710 "$STATE"
chmod 700 "$STATE/secrets"
chmod 600 "$STATE/.env"
chown -R neo-worker:neopoke "$STATE/workspace"
chmod 2775 "$STATE/workspace"
chmod 755 "$STATE/scripts"

step "pi"
mkdir -p "$PI_DIR/extensions"
printf 'export { default } from "/opt/neopoke/packages/router/src/index.ts";\n' > "$PI_DIR/extensions/neopoke-router.ts"
if [ ! -s "$PI_DIR/auth.json" ]; then
  key=$(sed -n 's/^OPENCODE_API_KEY=//p' "$STATE/.env")
  jq -n --arg k "$key" '{"opencode-go": {type: "api_key", key: $k}}' > "$PI_DIR/auth.json"
fi
chown -R neo:neopoke "$NEO_HOME/.pi"
chmod 2770 "$NEO_HOME/.pi"
find "$NEO_HOME/.pi" -type d -exec chmod 2770 {} \;
find "$NEO_HOME/.pi" -type f -exec chmod 660 {} \;
sudo -u neo-worker mkdir -p "$WORKER_HOME/.config"

step "sudoers"
printf 'Defaults:neo umask_override, umask=0007\nneo ALL=(neo-worker) NOPASSWD:SETENV: /usr/local/bin/pi\nneo ALL=(ubuntu) NOPASSWD: /usr/bin/rex, /usr/bin/cat, /usr/bin/ls -1p /home/ubuntu/projects\n' > /etc/sudoers.d/neopoke.new
chmod 440 /etc/sudoers.d/neopoke.new
visudo -cf /etc/sudoers.d/neopoke.new >/dev/null && mv /etc/sudoers.d/neopoke.new /etc/sudoers.d/neopoke

step "neo"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL "$HQ/cell/neopoke-cell.tar.gz" | tar -xz -C "$tmp" ./deploy/cell/update
"$tmp/deploy/cell/update" --force
systemctl enable --now neopoke-rex neopoke neopoke-tunnel neopoke-checkin.timer neopoke-update.timer >/dev/null

step "checking in"
for _ in $(seq 1 30); do
  if /opt/neopoke/deploy/cell/checkin 2>/dev/null; then
    echo
    echo "Done. Open $HQ and sign in as $EMAIL."
    echo "Sign these in once, so agents can work on your repos:"
    echo "  sudo -iu ubuntu claude /login"
    echo "  sudo -iu ubuntu gh auth login"
    echo "  sudo -iu neo gh auth login"
    exit 0
  fi
  sleep 3
done
die "the cell started but could not check in; see: journalctl -u neopoke-tunnel -u neopoke-checkin"
