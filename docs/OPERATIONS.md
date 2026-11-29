# Operating rules

These apply to every agent that touches neopoke: neo's workers, durable task
agents (Claude Code, Codex, OpenCode), interactive pi, and Hanz. They exist because each was learned the
hard way.

## 1. Change the repo, never the server

The server (`ssh neopoke`, checkout at `/opt/neopoke`, services run as the `neo` user, workers as `neo-worker`) is a deploy target, not a
workspace. Every deploy runs `git reset --hard origin/main`, so anything edited
directly on the box is silently thrown away on the next push, and until then
the box is running code that exists nowhere else.

Self-improvement and every other change therefore go: edit in a clone of the
repo, run `pnpm typecheck && pnpm test` and, in `apps/agent`, `go vet ./... &&
go test ./...`, commit, push. CI (`.github/workflows/deploy.yml`) typechecks
and tests both, then reaches the box over Tailscale and runs
`deploy/deploy.sh`, which pulls main, rebuilds, and restarts the daemon. That
is the only path code takes to the server.

Runtime state (`~/.neopoke/`: DB, decisions log, provider override, secrets)
lives on the box and is not in the repo. Editing that is configuration, not
code, and is allowed; still prefer making the change reproducible.

Once branch protection is on, workers push branches and open PRs; only a merge
to main deploys.

## 2. Restart the daemon properly, never kill it

The daemon is `neopoke.service` under systemd. A correct restart is:

```
sudo systemctl restart neopoke     # or: a push to main, which does this for you
```

systemd sends SIGTERM; the daemon's handler shuts down workers, closes pi
sessions and the databases, and exits; systemd starts the new code. Never
`kill -9`, `pkill node`, or `pkill pi`: that orphans worker processes, skips
the database close, and leaves tasks in `running` with no owner (the daemon
marks them failed on the next boot, but the work is lost).

Before restarting, check `curl -s localhost:7331/tasks?active=1`. If workers
are mid-task, either wait, or accept that they will be marked failed and Hanz
will be told.

After restarting, confirm it: `systemctl is-active neopoke` must be `active`,
`journalctl -u neopoke -n 5` must not show `status=1/FAILURE`, and the last
line of `~/.neopoke/daemon.log` should be the login line. A service stuck in
`activating` with a climbing restart counter is crash-looping; read the log,
fix the code in the repo, push.

## 3. Go must build; TypeScript must run under Node's type stripper

The daemon, the text shim and the recipes are one Go binary (`apps/agent/cmd/neopoke`,
code in `apps/agent/internal`), built on the box by `deploy.sh`. A package that does not
build fails the deploy before anything restarts; `gofmt -l`, `go vet ./...` and
`go test -race ./...` must be clean before pushing.

What stays TypeScript is what pi loads: the router (`packages/router`) and the manager
and worker extensions (`apps/agent/src`). pi runs it without a build step, which rejects
parameter properties (`constructor(private x: T)`), enums, namespaces, and
`import x = require()`. `tsconfig.base.json` sets `erasableSyntaxOnly` so
`pnpm typecheck` fails on these; a green typecheck is required before pushing. (A
scheduler commit once took the daemon down for 19 hours of crash-looping over one
parameter property.)

## 4. Secrets stay out of the repo

API keys and tokens live in `~/.neopoke/.env` on the box and the laptop, mode
600, and are gitignored. Never commit them, never print them into logs or chat.

## 5. Observability

- **Deploy gate:** `deploy/deploy.sh` fails (and so the GitHub Actions run goes
  red, which emails Hanz) unless the daemon is `active` and its API answers
  within 60 s of the restart. A broken daemon can no longer ship green.
- **Watchdog:** `neopoke-watch.timer` runs `deploy/watch.sh` every 2 minutes on
  the box. If the service is not active, its restart counter climbed, or the
  API is silent, it posts to Hanz's Matrix room via `deploy/alert.sh` using the
  bot token directly (no dependency on the daemon), rate-limited to one alert
  per 30 minutes, plus one "healthy again" notice on recovery. It needs two
  consecutive bad checks (a lone bad check is usually a restart in progress)
  and stands down while `~/.neopoke/.deploying` exists (deploy.sh sets it). Alert room:
  `NEOPOKE_ALERT_ROOM` in `~/.neopoke/.env`.
- **Auto-fix:** errors become fix tasks on their own (see "Errors are never left
  unhandled" in `docs/ARCHITECTURE.md`). A new error source should report to the
  incident tracker (`d.report(...)` in the daemon, `POST /incidents` from a recipe)
  rather than only logging. If the daemon is down, the watchdog starts the
  `durable.agent` agent in Rex window `neopoke-agent:autofix-daemon`.
- **Units live in the repo** (`deploy/systemd/`) and are installed on every
  deploy. Do not hand-edit `/etc/systemd/system/neopoke*`.
- Not covered: the box itself being down. That needs an external check
  (e.g. healthchecks.io pinged by the watchdog); add when it matters.

## 6. Settings vs prompts vs code

Three tiers, cheapest first. A **setting** (numbers, lists, switches) changes
through neo's `settings` tool or the daemon API and applies immediately. A
**prompt** change (`apps/agent/prompts/*.md`, provider criteria) is a push;
workers may do these without review. **Code** is a push with green typecheck,
vet and tests. Don't solve a settings problem with code.

The manager's prompt has two layers. `apps/agent/prompts/neo.md` is the system
prompt: how neo works, the same for everyone. `~/.neopoke/user.md` is the user
prompt: who the owner is and how they want to be talked to. It is not in the
repo. When it is missing, the manager starts with `prompts/onboarding.md`
instead, asks the owner about themselves in chat, and saves the answer with its
`save_user_prompt` tool (`PUT /user-prompt`). Edit the file by hand or ask neo
to change it; new conversations pick it up.

## 7. Privilege split

Provisioned once by `deploy/provision.sh` (run as ubuntu). Three principals:

| who | runs | can read |
|---|---|---|
| `neo` | daemon, sidecar, text shim, Chrome, manager sessions, scheduler scripts, git | `/home/neo/.neopoke` (state + `secrets/`, mode 700), shared pi dir |
| `neo-worker` | worker sessions only, spawned by the daemon via `sudo -n -u neo-worker pi` | workspace (`/home/neo/.neopoke/workspace`, owned by it), shared pi dir, the checkout. Not the state dir, not `.env`, not secrets |
| `ubuntu` | CI ssh + `deploy.sh` (full sudo) | everything |

The only sudoers rule is `neo -> neo-worker` for `/usr/local/bin/pi` with `SETENV`, so the
daemon can hand a worker a curated environment (`NEOPOKE_ROLE=worker`, browser URL, artifact
dir, `PI_CODING_AGENT_DIR`) and nothing else. Workers write artifacts group-readable (umask 0007)
so the daemon can deliver them. Integration tokens (Google etc.) go under `/home/neo/.neopoke/secrets/`
and are only ever used by the daemon; workers ask the daemon's loopback API instead.

## 8. Logged-in site sessions

neo keeps its own browser sessions (LEARN/D2L today). Two mechanisms, in this order:

1. **Keepalive** (browser sidecar): fetches `NEOPOKE_KEEPALIVE_URLS` every
   `NEOPOKE_KEEPALIVE_SECONDS` (default 180). D2L expires an idle session in under ten
   minutes, so the interval has to stay well inside that; at 600s every cycle found the
   session dead and triggered a fresh SSO login.
2. **Login on demand**: on 401/403 the sidecar asks the daemon (`POST /sites/relogin`,
   or `/sites/login` when it needs to wait) to log in with the credentials in
   `~neo/.neopoke/secrets/site-<site>.json`, then retries once. The D2L recipe and
   `fetch_as_user` both go through this, so an expired session self-heals in ~6s.

Hanz is only messaged if a login is still running after 15s, which means Duo is actually
waiting on him. These automatic logins can each text him a Duo passcode, so after one fails the
daemon tells Hanz why, once, and refuses further automatic logins to that site for 6 hours
(answering `paused`). A login he asks for through neo (`site_login`, which sends
`"asked": true`) always runs and lifts the pause when it works.

Duo verifies Hanz by text (his account has no push). The scripted login clicks "Send a
passcode" (through "Other options" if Duo opens on another method) and tells the daemon
(`POST /sites/code-sent`), which asks Hanz for the code. While that login waits, a message
of only digits in the notify room skips neo and goes to the sidecar (`POST /login/code`),
which types it into Duo. A login waits up to 4 minutes for the code. If Duo offers no text,
the login fails at once with what Duo asked for.

The board's **Logins** tab (hq.hanzpo.com/?view=logins) is the other way in. It shows
each site's session (from the last login, a fetch that found it expired, or a **Check**,
which opens the login URL without logging in: a live session goes straight through), starts
a login like `site_login` does, follows a running login step by step with a picture of the
browser tab every 1.5s, and takes the Duo passcode. The chat request for the code links to it.
The daemon keeps this state in memory, so it starts empty after a restart.

Sites are configured in the `sites.logins` setting: `site|host1,host2|login URL|done origin|optional credential site`. The final field lets separate service-provider sessions (for example, LEARN and the exam schedule) reuse one credential file. A `browse` that gets bounced to a configured site's sign-in page logs in and runs once more.

## 9. Logs

Both services log to `/home/neo/.neopoke/*.log`, rotated daily and at 10M (7 kept).
They are quiet on purpose: routine success is not logged, so anything that appears is
worth reading. `NEOPOKE_BROWSER_VERBOSE=1` on the sidecar turns per-request and
per-sweep lines back on for debugging. A failed site login writes the pages it saw to
`~neo/.neopoke/shots/login-N.png`; a successful one leaves nothing behind.

## 10. The notes vault

Hanz's nsync vault is cloned at `/home/neo/vault` (vault `personal`) and kept in step by
`neopoke-nsync.service` (`nsync daemon` as `neo`, log `~/.neopoke/nsync.log`). The daemon
reads notes from the folder and writes through `nsync` (`merge`, `edit`, `add`), so its
saves merge with edits from Hanz's other devices. The box has its own token,
`neopoke-box`; `nsync tokens revoke` on the laptop cuts it off without touching his other
devices. Notes Hanz wants kept from neo go in a separate vault the box never clones.

nsync's repo is private, so the box builds it from a copy:

```sh
rsync -a --delete --exclude target --exclude server/node_modules --exclude .git ~/projects/nsync/ neopoke:/tmp/nsync-src/
ssh neopoke 'cd /tmp/nsync-src && ~/.cargo/bin/cargo build --release && sudo install -m 755 target/release/nsync /usr/local/bin/nsync && sudo systemctl restart neopoke-nsync'
```

Without `/usr/local/bin/nsync` or the vault folder the unit doesn't start and the board's
notes and to-do routes answer 503; everything else keeps working.

## 11. UI changes

Board and iOS work follows `docs/UI.md`: build from the shared blocks (`apps/board/src/hooks.ts`,
`ui.tsx`, `apps/ios/Agents/Theme.swift`) instead of beside them, model async flows as
state machines, and before calling UI work done run `pnpm --filter @neopoke/board test` and
`pnpm --filter @neopoke/board walk`, then read the screenshots it saves.
