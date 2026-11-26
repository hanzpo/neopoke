# neopoke architecture

What the system actually is, as built. If something here disagrees with the code, the
code is right and this file is a bug: fix it in the same change.

## One paragraph

neo is Hanz's assistant. He talks to it in a Matrix room from whatever device is at
hand. A daemon on his own EC2 box bridges that room to a `pi` agent process, the
**manager**, which is the only thing that talks back to him. The manager owns no file
or shell tools; real work goes to background **workers**, separate `pi` processes
running as a different, less privileged user. Alongside the conversation, a **scheduler**
runs **recipes**: deterministic scripts that watch his courses for deadlines, brief him
each morning, triage his inbox, remind him before events and catch new internship postings. **Jev** (TypeSafe System
One) makes the small classification calls throughout, because they need to be fast,
cheap and calibrated, not creative.

## The shape

```
Matrix room ──► daemon (apps/agent, Go) ──► manager pi session (one per room)
                   │                                    │ delegate / tasks / stop / message
                   │                                    ▼
                   │                              worker pi sessions (user: neo-worker)
                   │                                    │ browse / fetch_as_hanz / send_file
                   │                                    ▼
                   ├──► loopback API :7331 ◄──────  browser sidecar :7332 ──► headless Chrome
                   │        ▲                                                  (Hanz's logins)
                   └──► scheduler ──► recipes ──────┘
                            (deadlines, brief, triage, reminders)
```

Everything runs on one box. Nothing is exposed publicly: the API and the sidecar listen
on loopback, and the box itself is reachable only over Tailscale.

## Where Jev is used

Jev answers bounded questions with calibrated probabilities. It never generates text.

| Decision | Where | Questions |
|---|---|---|
| Which model answers this turn (only with 2+ providers) | `packages/router/src/decide.ts` | `route` (choice), `complexity` (score) |
| Ephemeral or durable task | `apps/agent/internal/tasks/judge.go` | `kind` (choice) |
| Did the agent finish, or does it need Hanz | `apps/agent/internal/tasks/judge.go` | `state` (choice), `waiting` (noul) |
| Is this a new conversation | `apps/agent/internal/session/policy.go` | `new_task`, `needs_context` (both noul) |
| Is this worth remembering | `apps/agent/internal/memory/policy.go` | `has_fact`, `kind` |
| Which past turns answer this | `apps/agent/internal/history/service.go` | relevance per candidate |
| Does this email need action | `apps/agent/internal/recipes/proactive.go` | `needs_action`, `urgency`, `kind`, `injection` |
| Is a new company at the internship bar | `apps/agent/internal/recipes/swejobs.go` | `tier` (choice), once per company, cached |

It is called directly over HTTPS (`apps/agent/internal/jev` in the daemon and recipes, `packages/jev` in the router), with retries on 429 and
529 and a JSONL decision log at `~/.neopoke/decisions.jsonl` for later evaluation.

## Components

### Daemon (`apps/agent/internal/daemon`)

Go, one binary (`apps/agent/cmd/neopoke`) that is also the text shim (`neopoke textshim`)
and the recipes (`neopoke recipe <name>`); `deploy/deploy.sh` builds it on the box. What pi
loads stays TypeScript: the router and the manager and worker extensions.

Owns the Matrix connection, the manager sessions, the task queue, the scheduler, memory,
history, settings, the Google clients and the site-login service. One `pi --mode rpc`
subprocess per room, wrapped by `apps/agent/internal/pirpc`.

Each incoming message gets: a freshness decision (reset the thread or continue), a memory
recall block, and any notices posted since the manager last spoke. One message does not
mean one reply. A turn posts each answer the model finishes, so it may post none, one or
several. A message that arrives while neo is answering is steered into that turn (pi reads
it before its next step) instead of getting a turn and a reply of its own; messages that
pile up before a turn starts are answered together. A picture sent without words waits
1.5s for the words that often follow it. Messages are recorded in history when they
arrive, and each answer when it is posted.

### Manager and workers

The manager (`apps/agent/src/manager/tools.ts`) has exactly one kind of power: it calls the
daemon's loopback API. Delegation, task control, schedules, memory, settings, email,
calendar and site logins are all API calls. It cannot touch the filesystem.

Workers (`apps/agent/src/worker/tools.ts`) are the opposite: file, shell and browser tools,
no secrets. They run as `neo-worker` through one sudoers rule, with a curated environment.
A worker that needs a credential is expected to stop and say so.

### Models (`packages/router/models.yaml`)

One file says which model fills each role: `gatekeeper` (the manager), `ephemeral`
(workers), `extract` (memory) and `text_shim` (the browser's text helper). Every call
site asks for a role instead of naming a model, so a switch is a one-line edit; a
per-host override at `~/.neopoke/models.yaml` merges over it key by key. All roles run
on OpenCode Go (pi's built-in `opencode-go` provider, key in neo's pi `auth.json`).

Picking a model is repeatable: `pnpm models` lists what Go offers now, what changed
since the last run and what pi does not know yet (`--sync` adds those to pi's
`models.json`, since pi's catalog lags Go's), and flags roles pointing at retired or
unsafe models. `pnpm replay --models a,b` replays the last 50 real gatekeeper turns
through candidates, with the real manager tools pointed at a stub API, and writes a
side-by-side report.

### Router (`packages/router`, a pi extension)

Loaded into every pi session. On each turn it asks Jev which provider should answer and
switches if the margin is convincing (margin > 0.3, confidence > 0.5, to avoid flapping
mid-conversation). Providers come from `providers.yaml`, overridable per host at
`~/.neopoke/providers.yaml`; a `pi` provider's model can be `@role` to take it from
`models.yaml`. Providers are models pi can call (`kind: pi`); CLI agents
such as Claude Code run as durable tasks instead. Commands: `/router auto|pin|unpin|list|disable|enable|why|reload`.

Today there is one provider, the gatekeeper, so the router skips Jev and just keeps that
model active. Hard reasoning and coding are not a model switch inside the conversation
any more; they become durable tasks.

Workers do not route: they have no Jev key, and `NEOPOKE_ROLE=worker` turns routing off.

### Tasks (`apps/agent/internal/tasks`)

A SQLite queue with two kinds of task. When the manager does not say which, Jev picks
(`tasks.kind`); Hanz can override in his message.

- **Ephemeral**: a pi worker on the cheap `ephemeral` model for small jobs. The runner
  starts it, streams tool names back as progress, records every message, tool call and
  result in `task_log` (the board shows it as the job's conversation), and interprets
  the final message: a
  line starting with `BLOCKED:` becomes a question for Hanz, anything else is the result.
  Tasks can be stopped (abort) or redirected mid-run (steer). Concurrency is a setting.
- **Durable** (`durable.go`): a coding agent running interactively in
  [Rex](https://www.superlogical.com/rex/docs/), for hard or long work. One window per task
  (`task-<id>` in Rex session `neopoke-agent`): block 0 runs the agent in its permissive mode,
  block 1 is a shell, block 2 an optional dev server. `rex.go` drives it with the `rex` CLI. On
  EC2 it runs as `ubuntu` (the daemon has one sudoers rule for `ubuntu`'s `rex`; working
  directories live under `/home/ubuntu/projects`); on the Mac over SSH, against the Rex app's
  own server. The manager types
  into the agent, runs shell commands, presses keys (`keys.go`: Ctrl-C, Escape, Enter,
  arrows, or text typed with no Enter, for the y/n questions, menus and permission
  dialogs a message cannot answer; `task_keys`, `POST /tasks/<id>/keys`) and reads the
  screen through the API; Hanz can attach to the same window. The agent's hooks POST to `/durable/<id>/hook` with a
  per-task token: `Stop` carries its last message and Jev decides finished or needs Hanz
  (`durable.stop`).
  **Agents** (`agent.go`, `tasks.agent`): each task runs one of Claude Code
  (`agent_claude.go`: hooks and status line through `--settings`), Codex
  (`agent_codex.go`: YOLO mode, its own hooks given with `-c`, transcript and rate limits
  from its rollout JSONL) or OpenCode (`agent_opencode.go`: a private server with
  `--auto`, and `apps/agent/opencode/plugins/neopoke.js`, which posts the same hooks and
  writes the transcript). Each agent supplies its launch command, startup screen,
  interrupt keys, hook mapping, transcript parser and title; the controller is the same
  for all of them. The `durable.agent` setting picks the default (the board, the app and
  neo's `delegate` can name another), and `durable.model.<agent>` overrides an agent's
  model. Adding an agent is one file that implements `Agent`, plus its id in the
  `durable.agent` setting's choices. An agent missing on a host fails the task right
  away ("codex is not installed on ec2"); each one needs its own login there. The stop is announced after 20s
  unless a new prompt or a real subagent starts first; if a restart loses that timer, the
  watchdog announces it a minute later. A watchdog also asks Jev whether a session quiet
  for an hour is stuck at a prompt (`durable.stuck`).
  A pull request the agent opens (`pulls.go`: the result of `gh pr create` or GitHub's
  `create_pull_request` in its transcript; PRs it only mentions don't count) becomes the
  task's `pr`. The watchdog asks the daemon's `gh` for its state, checks and branch each
  minute until it is merged or closed, and the board and app show it on the card and in
  the task. A merge while the agent is awaiting instructions closes the task, since merging
  is Hanz saying it is done; merged while the agent still works, it closes once it finishes.
  Statuses: **backlog** (saved for later, no Rex window yet; promoted to `queued` when started), queued, running, blocked (the agent asked something), **awaiting** (it
  finished its turn; the window stays open for more instructions) and done. Only closing
  the task (Hanz's call, from chat or the board) makes it done. A durable task attached to a GitHub `repo`
  automatically clones the repo on the target host if missing, creates an isolated git worktree
  (`<WorkRoot>/.worktrees/<name>/task-<id>` on branch `neo/task-<id>`) with `.env*` files copied from the base checkout
  (unless `main_checkout` is opted into), and removes the worktree on close when clean/merged (keeping dirty or unpushed worktrees
  flagged for manual cleanup). Durable results are not
  relayed through neo's chat: Hanz follows them on the board and the app, and neo only
  hears about a task when its agent needs him (blocked). The phone gets a notification that
  opens the task when the agent finishes its turn or the task fails. An awaiting task left for a day is
  marked as such on its card.
  On EC2 the Rex server runs as its own unit (`neopoke-rex`, as `ubuntu`, on
  `/run/neopoke-rex/server.sock`), so windows outlive daemon restarts and deploys; on boot the
  daemon re-adopts them. It also listens on the tailnet at `http://neopoke:7400` through the box's
  tailscaled, admitting only the tailnet owner, so the Rex app on the Mac opens its sessions as
  the host `neopoke`. The daemon never starts a Rex
  server itself: a Mac whose Rex app is not running counts as asleep. A queued task whose host
  cannot be reached stays quietly queued and retries each tick; a host that refuses neopoke (an
  unauthorised key, a missing `rex`) is reported to Hanz right away, since retrying will not
  fix it. Rate limits reach the board's usage card per agent: Claude's from
  its status line (`apps/agent/scripts/claude-statusline.sh`), Codex's from the token
  counts in its transcript.

### The board (`apps/board`, `apps/agent/internal/daemon/board.go`)

A React app called HQ at hq.hanzpo.com (Cloudflare static assets; deployed by the `board`
workflow, or `pnpm --filter @neopoke/board deploy`). It talks straight to the daemon,
never through Cloudflare: the daemon serves the board API on loopback :7340 and
`tailscale serve` publishes it to the tailnet only, at `https://neopoke.<tailnet>.ts.net`.
Every `/api` request carries a Google ID token for an email in `NEOPOKE_BOARD_EMAILS`.
Pages (Browsers and Settings sit under More):
- **Home** (`/api/today`): a greeting, tasks waiting on Hanz, todos due within three days or
  under the first heading, the calendar, D2L deadlines and inbox items needing action.
- **Agents**: every task as a board (including the leftmost Backlog column), a list (quick jobs too), a canvas of agent cards and
  named groups Hanz drags around (`/api/canvas`, stored in the `canvas` table), or chats.
- **Projects** (`/api/projects`, `internal/projects`): Hanz's `hanzpo/*` GitHub repositories synced via `gh api graphql`
  (description, homepage, default branch, CI status, open PRs + checks) paired with host checkouts (`ec2`, `mac`),
  per-repo preferences (`pinned`, `default_host`, `default_agent`), one-shot repo creation (`gh repo create`), PR merge/close,
  and each repo's active agents and backlog tasks.
- **To-dos**: `to do.md` in his notes vault, via `nsync tasks/edit/add` (`internal/vault`).
  "Run with agent" starts a task from a line, links it with a block id and an `agent::`
  field, and the daemon ticks the line when the task is done.
- **Notes**: the vault's notes in a Markdown editor. Saves send the version they started
  from, and the daemon merges with changes from his other devices through `nsync merge`.
- **Chat** with neo, and a ⌘K palette over all of it.
- **Jobs** (`/api/jobs`, `internal/jobs`): every posting the `swejobs` recipe passes, imported
  each minute, plus jobs added by link. A job's `stage` moves only by the `jobs.Pipeline`
  machine (`internal/fsm`: one conditional update per move, logged in `job_moves`). Fill
  opens the job in the box's Chrome and runs the Job Form Autofill extension's scanner,
  classifier and filler (`internal/jobs/autofill`, copied from that repo) with Jev on the
  daemon's key; on Workday it signs in or makes an account (`job_accounts`). It never
  submits: the job waits in Review with its tab held for Hanz to take over in Browsers.
- **Browsers** (`/api/browser`, `daemon/browser.go`, `internal/cdp`): the box's Chrome tabs,
  each viewable live (Chrome's screencast over server-sent events) and drivable with Hanz's
  mouse and keyboard (CDP input). A tab an agent works in is held by it until Hanz touches
  it. Site logins are a tab of the same page.
- **Settings**: every setting in the catalogue, with labels, types and choices from
  `GET /api/settings`; theme and pane widths are kept per device in the browser.

Each task page has the conversation, live terminal blocks (with a key bar, and the screen
takes typed keys when clicked) and activity. Each agent's and OpenCode Go's usage sits in
the sidebar. Hanz can message the agent, run commands, start a dev server, interrupt or
close tasks from it. `/api/stream` pushes task changes, each running agent's last output
line and vault changes from one poller (`stream.go`), so the pages don't poll every card. The Logins tab shows neo's
site sessions, starts logins, follows a running one with the browser's picture and takes the
Duo passcode (`/api/logins`, backed by `internal/sites` and the sidecar's `/login/status`,
`/login/shot` and `/session`). The same listener
takes hook reports from the Mac, which has no loopback path to the daemon.

### Scheduler and recipes (`apps/agent/internal/scheduler`, `apps/agent/internal/recipes`)

Cron jobs in SQLite, ticking every 15s. Two kinds of job: run an approved script from
`~/.neopoke/scripts`, or start a worker with a goal. Recipes are the scripts, and they are
deliberately deterministic: no model, so their behaviour is reviewable and their failures
are debuggable.

- `d2l-deadlines` polls D2L and public course pages, diffs against last run, posts
  changes, and mirrors deadlines into Google Calendar.
- `proactive brief|triage|remind` posts the morning brief, scores new mail with Jev, and
  reminds before timed events.
- `swejobs` runs every minute: polls ~200 company job boards (Greenhouse, Lever, Ashby,
  Workday, and career sites such as Uber, TikTok, LinkedIn, Bloomberg and Shopify) plus the
  community lists on GitHub (Simplify, vanshb03, speedyapply, a Canadian list, NUFT)
  with ETag conditional requests, and marks `notified` (for the
  Jobs page, which pushes each new one to the phone)
  each new SWE/quant internship in the US or Canada at a company at the bar (curated list
  in `swejobs-companies.json`, `swejobs.allow`/`swejobs.block`, and Jev for companies it
  has not seen). Security, data science, QA, hardware and business roles are filtered out
  by title. A Simplify listing is news when the bot has not seen it before; its term and
  category tags are not trusted. A board seen for the first time is recorded silently.
  One job on several lists is passed once: postings match on their canonical URL, or on
  company and title folded by `NormCompany`/`NormTitle` within 21 days. Short links
  (`go.vansh.nyc`) are followed to the real job URL first.


Recipes are separate processes, so they reach the daemon through its API
(`apps/agent/internal/recipes/shared.go`) rather than sharing objects with it.

### Browser sidecar (`apps/browser`, Python)

A stdlib HTTP server on :7332 in front of one headless Chrome that holds Hanz's logins.
`/fetch` runs `fetch()` inside a warm same-origin tab, so anything he is signed into is
readable as him; `/login` drives a username/password/Duo flow deterministically; `/browse`
hands the page to jev-ultrafast to drive toward a goal; `/screenshot` captures a page.
Pure page logic lives in `pagelogic.py` and is unit-tested without a browser.

Sessions expire fast (D2L drops an idle one in about five minutes), so a keepalive touches
them every 180s and any 401/403 triggers a re-login and one retry.

### Memory and history (`apps/agent/internal/memory`, `apps/agent/internal/history`)

Two different things. Memory is lossy and semantic: durable facts about Hanz, gated by Jev
on the way in and reranked by Jev on the way out. History is exact and dated: every turn,
searchable with FTS5, for when he refers to something specific from weeks ago.

Memory is kept as Markdown notes in Hanz's vault (`agents/neo/`, one note per topic, one
fact per line with a `^id`), so he can read and edit it in his notes app. The `facts` table
is the index for recall and maps each row to its line. Writes go to the note first; a sync
reconciles the table with his edits; deleted lines go to `forgotten.md` and are not learned
again. A nightly job (`memory-consolidate`, 4am) tidies the notes from the day's chat. See
`apps/agent/internal/daemon/README.md` for the details.

### Google (`apps/agent/internal/google`)

One OAuth client, refresh token in the secrets directory, used only by the daemon. Gmail
is read plus drafts, never send. Calendar is full read/write on his main calendar, with an
idempotent upsert keyed by a private property so recipes can sync without duplicating.

### Data

Everything lives under `~neo/.neopoke`:

| What | Where |
|---|---|
| All tables (tasks, schedules, deadlines, memory, history, settings, triage) | `neopoke.db` (SQLite, WAL) |
| Secrets (Google, site credentials) | `secrets/`, mode 700, daemon only |
| Bot login, env, model and provider overrides | `matrix.json`, `.env`, `models.yaml`, `providers.yaml` |
| Chrome profile and cookies | `chrome-profile/`, `cookies.json` |
| Worker scratch space | `workspace/`, owned by `neo-worker` |
| Records | `decisions.jsonl`, `audit.jsonl`, `*.log` |
| neo's memory, as notes Hanz edits | `agents/neo/` in the vault (`NEOPOKE_VAULT`) |
| Latest rate limits per agent | `agent-usage.json` |

There is no separate database server and no ORM: `node:sqlite` directly.

### Errors are never left unhandled (`apps/agent/internal/incidents`)

Every error ends with someone working on it. Error sites report to the incident tracker
under a stable key; once an error is real it opens a durable task on the box (with the
`durable.agent` agent)
("Auto-fix: ...", working in `/home/ubuntu/projects/neopoke`) to find the cause, fix it
with a test and push, and Hanz gets a one-line notice with the task number. Sources:

- a scheduled job that has failed, with no success since, for 10 minutes (so a deploy's
  restart never counts);
- the latest deploy run on main failing in CI (polled with `gh` every 5 minutes);
- the daemon itself: a manager turn or relay failing twice in an hour, memory ingest
  three times, Jev five times, the channels failing to set up, and a previous run that
  crashed (the `.running` marker is still there at boot);
- a worker task failing twice in 6 hours with the same error, or a durable task that
  fails to start;
- recipes, through `POST /incidents` (swejobs: a job board down for an hour).

All of it happens in the **Errors** channel (`errors.room`, created on first boot like
the other channels): the notices, the fix tasks (whose progress and questions go to their
room), scheduled-job failures relayed to neo, and swejobs board outages. The channels Hanz
talks in only carry what they are for.

Fix tasks must not pile up on an error that persists, so:

- while an error's fix task is open, a recurrence is passed to it (at most hourly)
  instead of opening another;
- errors with the same cause (`Report.Cause`, compared by `incidents.Signature`, which
  drops URLs, paths and numbers) share one task: two jobs failing on one revoked Google
  grant, Workday boards down for the same maintenance, every red CI run on main;
- at most 2 fix tasks run at once; the rest wait in a queue that `Pump` drains as tasks
  finish (and every minute), and leave it if they stop recurring for a day;
- after a fix task ends, the same error or cause waits 24 hours before another opens,
  and one error gets at most 2 tasks a week;
- at most 6 fix tasks open a day.

Whatever is held back, and a fix task that fails itself, goes to Hanz in the Errors
channel instead, at most once a day per error. Nothing is counted while `.deploying` is fresh. When the
daemon is down and can't do any of this, the watchdog (`deploy/watch.sh`) starts the
`durable.agent` agent in Rex itself (`deploy/autofix-daemon.sh`, at most once per 6 hours).

### Cells: HQ for other people (`deploy/cell`, `apps/board/worker`)

Anyone else who signs in at hq.hanzpo.com gets their own copy of the daemon, a **cell**,
on an Ubuntu VM they own. Hanz's box is unchanged; a cell is the same daemon with a
different env file.

- **Control plane**: the board's Worker. D1 (`hq-cells`) maps each email to a pairing
  code, a hashed cell secret and the cell's current URL. `/.auth/token` answers Hanz with
  his token as before, and anyone else with their token plus their cell's state: its URL,
  a pairing code to set one up, or offline (no check-in for 3 minutes).
- **Install**: the board shows `curl -fsSL https://hq.hanzpo.com/install.sh | sudo bash -s
  <code>`. The script pairs (`/.cell/pair` trades the code for a secret), asks for the
  owner's name, time zone, GitHub username, OpenCode Go key and TypeSafe key, installs
  Node, pnpm, pi, Rex, cloudflared, gh and Claude Code, sets up `neo`, `neo-worker` and
  `ubuntu` like the box, and starts the units in `deploy/cell`.
- **Bundle**: `deploy/cell/bundle` packs the source (no iOS app, docs, CI or box scripts)
  with the daemon built for linux/amd64 and arm64. The `cell` workflow puts it in R2
  (`hq-cells`) and the Worker serves it at `/cell/neopoke-cell.tar.gz`. Cells update
  nightly (`neopoke-update.timer`).
- **Reaching a cell**: a cloudflared quick tunnel publishes the board API (:7340).
  `neopoke-checkin` tells `/.cell/checkin` the tunnel's URL every minute, and the board
  talks to that URL. The daemon checks the same auth.hanzpo.com token, allowing only the
  cell owner's email.
- **What a cell leaves out** (`NEOPOKE_CHAT=local`): Matrix (chat lives in history and
  the board is the only way in; `matrix.Local`), Google, recipes, the browser sidecar,
  self-fix tasks and the CI watch. The board hides Reader, Jobs and Browsers there.
- **Owner**: `NEOPOKE_OWNER_NAME` fills every prompt and message (`internal/owner`), with
  an optional profile in `$NEOPOKE_HOME/owner.md`; `NEOPOKE_TZ` sets the time zone and
  `NEOPOKE_GITHUB_OWNER` the account Projects lists.

## Security model

Three principals on the box: `neo` runs the services and holds the secrets, `neo-worker`
runs worker sessions and holds nothing, `ubuntu` is the CI login. The sudoers rules are
`neo` running `pi` as `neo-worker`, and `neo` running `rex` as `ubuntu` for durable tasks
(which makes `neo` as powerful as `ubuntu`; Hanz accepted that on 2026-10-05: a session
talked into something by injected content has root on the box). The loopback API needs a bearer token generated per
boot, which workers never see. Every mutating call and every worker tool call is appended
to `audit.jsonl`. Content arriving from outside (web pages, email) is data, never
instruction, which both personas state explicitly and Jev scores for injection attempts.

See `docs/OPERATIONS.md` for the operational rules and `docs/GOOGLE.md` for the token flow.

## Self-improvement loop

A worker can change this system. The rules are absolute and live in `prompts/worker.md`:
change the repo and push, never edit the deployed checkout, never kill the daemon. CI
typechecks, tests and deploys; the deploy drains running workers, restarts services and
gates on health. Commits authored by neo may not touch `deploy/` or `.github/`.

## Decisions already made

- **pi is the harness.** It already has auth, sessions, extensions and tool calling. Not
  worth rebuilding. Re-checked against opencode on 2026-10-05: still pi.
- **Cheap OpenCode Go models for the conversation and small jobs, a coding agent for hard
  ones.** Claude Code by default; Codex and OpenCode can take its place per task or as the
  default (2026-10-27), so no single subscription is required. Claude is only ever used
  through Claude Code itself, never through pi on the subscription login.
- **Jev for classification, never for prose.** Calibrated probabilities are the point.
- **The manager does not do work.** It delegates. This is what keeps the chat responsive
  and the privileged surface small.
- **Recipes are deterministic.** A model in a cron job is a debugging problem.
- **SQLite on one box.** The whole system is one user's assistant; a database server would
  be ceremony.
- **Matrix, not Discord.** Self-hosted, and the bot is not at the mercy of a platform.
