# neopoke

Personal proactive assistant. Runs as a daemon on EC2, talks over Discord,
routes model calls through a Jev-based router, and runs deterministic recipes
on cron.

## Layout

```
apps/agent/     the daemon (placeholder health server for now)
deploy/         docker-compose + the on-box deploy script
.github/        ci on PRs, deploy on push to main
```

## Local

```
pnpm install
pnpm dev          # runs apps/agent with --watch
pnpm typecheck
```

## Deploy

Push to `main`. The `deploy` workflow joins the tailnet as an ephemeral
`tag:ci` node, SSHes to the box, and runs `deploy/deploy.sh`, which pulls
`main`, rebuilds the images on the box, restarts, and waits for `/health`
to report the new sha.

Manual: `ssh neopoke /opt/neopoke/deploy/deploy.sh`

### Secrets (GitHub Actions)

| Secret | Value |
|---|---|
| `TS_OAUTH_CLIENT_ID` / `TS_AUDIENCE` | Tailscale workload identity (federated) credential for this repo, `auth_keys` write scope, tag `tag:ci` |
| `DEPLOY_SSH_KEY` | private key whose public half is in the box's `authorized_keys` |
| `DEPLOY_HOST` / `DEPLOY_USER` | the box's tailnet IP and login user |
| `DEPLOY_KNOWN_HOSTS` | `ssh-keyscan -t ed25519 <tailnet ip>` |

Tailscale setup:

- Policy file needs `"tagOwners": {"tag:ci": ["autogroup:admin"]}` and a
  grant that lets `tag:ci` reach the box on port 22 (the default allow-all
  grant covers it).
- Trust credential subject must use GitHub's ID-qualified form, e.g.
  `repo:hanzpo@<owner-id>/neopoke@<repo-id>:ref:refs/heads/main`. The
  credential page shows the exact value it received after a failed attempt.
- Tailscale SSH must be **off** on the box (`sudo tailscale set --ssh=false`).
  When it is on, it intercepts port 22 for tailnet peers and rejects `tag:ci`
  before the key-based login is ever tried.

### On the box

The repo is checked out at `/opt/neopoke` (owned by the `neo` service user; see `deploy/provision.sh`). Runtime
config lives in `/home/neo/.neopoke/.env` (never committed). Persistent data is
the `neopoke_data` docker volume, mounted at `/data`.
