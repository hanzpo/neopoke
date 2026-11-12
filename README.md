# neopoke

Hanz's personal assistant, "neo". A daemon on his own EC2 box bridges a Matrix
room to a `pi` agent, hands real work to background workers, routes each turn to a
model through a Jev classifier, and runs deterministic recipes on a schedule
(course deadlines, a morning brief, inbox triage, event reminders).

`docs/ARCHITECTURE.md` describes how it fits together, `docs/OPERATIONS.md` the
rules for changing it safely.

## Layout

```
apps/agent/     the daemon: Matrix bridge, manager/worker sessions, tasks,
                scheduler, recipes, memory, history, Google, site logins
apps/browser/   Python sidecar in front of a headless Chrome holding the logins
apps/board/     the board (home.hanzpo.com): today, agents, to-dos, notes, reader, chat, logins
packages/jev/   typed client for TypeSafe System One (the classifier)
packages/router/pi extension that picks a model per turn
deploy/         provisioning, systemd units, Miniflux (the reader), the on-box deploy script
docs/           architecture, operations, UI practice, scheduling, Google setup, backlog
```

## Local

```
pnpm install
pnpm dev          # go run the daemon (apps/agent/cmd/neopoke)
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

The repo is checked out at `/opt/neopoke`, owned by the `neo` service user (see
`deploy/provision.sh`). All runtime state lives in `/home/neo/.neopoke`: the SQLite
database, the secrets directory, the Chrome profile, the workers' scratch space and
the logs. Nothing persistent is kept in a container. Services run as `neo`; worker
sessions run as `neo-worker`, which cannot read the secrets.
