# neopoke daemon (Go)

Bridges Matrix to pi (with the neopoke router loaded as a pi extension).
Each Matrix room is its own pi RPC session; the bot only acts on messages from
configured owners; encrypted rooms are skipped (this client has no E2EE).

## Where it runs

On the neopoke EC2 box under `systemd neopoke.service` (Restart=always), as the
`neo` user from `/opt/neopoke`, running `bin/neopoke daemon`: one Go binary
(`apps/agent/cmd/neopoke`) that `deploy/deploy.sh` builds on the box. The same
binary is the text shim (`neopoke textshim`) and the recipes
(`neopoke recipe <name>`). pi's subscription auth lives in
the shared `/home/neo/.pi/agent`; the daemon dials out to the Matrix homeserver,
so nothing inbound is needed. `deploy/deploy.sh` restarts it on every push to
main. Logs: `/home/neo/.neopoke/daemon.log`.

## Manager / workers

neo (the per-room pi session) is the **manager**: it talks to Hanz and has no
file/shell tools (`--no-builtin-tools`). Its tools come from
`apps/agent/src/manager/tools.ts` (a TypeScript pi extension loaded with `-e`) and are pinned at
session start: task control (`delegate`, `tasks`, `stop_task`, `message_task`),
`schedules`, memory (`remember`, `recall`, `forget`, `search_history`),
`settings`, email (`email_search`, `email_read`, `email_draft`), calendar
(`calendar_events`, `calendar_add`, `calendar_update`, `calendar_delete`) and
`site_login`. All of them call the daemon's loopback HTTP API
(`internal/daemon/api.go`, port 7331). Real work runs as **workers**: one
`pi --mode rpc` per task with full tools in the shared workspace
(`internal/tasks/runner.go`), tracked in SQLite (`~/.neopoke/neopoke.db`,
`internal/tasks/store.go`, modernc.org/sqlite). Up to 3 run at once. When a worker finishes
or blocks, the daemon prompts the manager with a `[system]` notice and posts
the manager's reply, so results arrive in neo's voice. Stop = RPC `abort`,
redirect = RPC `steer`, blocked workers stay alive until answered.

## Memory

`internal/memory/`: facts about Hanz in the same SQLite DB (`facts` + FTS5).
Two blocks go into the manager's prompt. When a manager session is new (a thread
reset, a restart, a deploy), its first prompt starts with `[earlier conversation]`:
the last `memory.recent_turns` (20) messages of the room's chat from the history
store, whatever thread they were in, each cut to 500 characters, 8000 in all. Within
a thread pi keeps the conversation itself, so this is sent once. Before each manager
turn the daemon also recalls facts: candidates = FTS hits + all live facts (cap 60)
minus those already shown to this session, one Jev call scores each for relevance,
and the top 5 whose expected level is at least "loosely related" (score >= 1, so a
coin flip between "not relevant" and "loosely" is dropped) are prepended as a
`[memory]` block.
After each turn, off the critical path, the daemon ingests: a deterministic
"remember/note that" check or a Jev gate (`has_fact` >= 0.5, or a confident
non-none `kind` with >= 0.35) decides whether to run the one generation step,
a toolless `pi -p` on the `extract` model (`models.yaml`) that emits self-contained fact
sentences. Each new fact is checked by Jev against existing ones and
supersedes a restated/updated one (history kept). neo also has `remember`,
`recall`, `forget` tools. Every decision is logged to `decisions.jsonl`
(sites `memory.gate`, `memory.supersede`, `memory.recall`, `memory.forgotten`,
`memory.migrate`).

With a vault (`NEOPOKE_VAULT`), the facts live as notes Hanz can read and edit, in
`agents/neo/`: `preferences.md`, `about.md`, `neo-goals.md`, `school.md`, `people.md`,
`projects.md`, `for-now.md`, plus `forgotten.md` and a short `neo-overview.md`. Each fact
is one line, `- <sentence> [since:: YYYY-MM-DD] [expires:: YYYY-MM-DD] ^<id>`, with
`expires` only in `for-now.md`. The note is picked from the kind (preference, goal,
ephemeral) or, for plain facts, the extractor's `topic` (school, people, projects,
else about). The `facts` table stays as the index: `block_id` and `note` tie each
row to its line, so recall, FTS and the per-session skip set work as before.

- Every write saves the note first (`vault.Save`, merged with edits from other
  devices), then the table. A superseding fact rewrites the old line in place,
  same `^id`; the old row is kept and points at the new one.
- A sync re-reads the notes on startup, before recall when the folder changed, and
  after every write. A line whose text changed replaces its row; a line moved to
  another note moves the row; a new line (no `^id`) gets an id and a row; a row
  whose `^id` is in no note was deleted by Hanz, so it is retired and its text goes
  to `forgotten.md`. A new line without an id that reads like a deleted one (word
  overlap >= 0.8) counts as an edit of it.
- Before saving a fact, it is checked against `forgotten.md`: near-exact text,
  then a Jev question. A match is not saved. `forget` moves the line to
  `forgotten.md`.
- `memory-consolidate` (scheduler job, 04:00 Toronto, `deploy/scripts/memory-consolidate`
  -> `POST /memory/consolidate`) retires expired lines, then runs one toolless
  `pi -p` on the `extract` model over the last day's chat and all the notes. It
  returns add/update/retire/move ops, applied through the same write path, one
  save per note. The daemon adds the job on startup if it is missing.
- On first start (no `agents/neo/`), the daemon creates the folder, registers it
  in `agents/INDEX.md`, exports the live facts (newest wording wins; near-duplicates
  by word overlap or Jev are superseded into it), and seeds the notes with one
  consolidation over `areas/goals.md`, `areas/school/` and `to do.md`.
- Without a vault, memory is SQLite only, as before.

## History (episodic)

`internal/history/`: every manager turn (user, neo, system notices) and each worker's
goal + final report go into a `turns` table (+FTS5) keyed by room and pi
thread. neo's `search_history` tool -> `/history?q=` -> FTS top 30 with ±1
neighbour turns -> one Jev call scores each excerpt -> top 8 rendered with
Toronto-time stamps. Facts are the summary; this is the record.

## Runtime model truth

The router appends a `## Runtime` line naming the actually-selected
`provider/model` to each turn's system prompt, so "which model are you" is
answered from data (models misreport their own version). `/router why` shows it.

## Worker tools

Workers get pi's built-ins (read, write, edit, bash) plus whatever pi packages
are installed on the box (`~/.pi/agent/settings.json` → `packages`). Currently
`npm:pi-web-access`: `web_search` (Exa, zero-config; it used OpenAI search via
the Codex login until Codex was dropped), `fetch_content`, `source_check`, `parallel`. That is
runtime config on the box (`pi install npm:<pkg>`), not repo code. The manager
is pinned to its own tools by an allowlist in `spawnManager`.

## Browser (jev-ultrafast)

Workers have a `browse(url, goal)` tool (`apps/agent/src/worker/tools.ts`, TypeScript, loaded with
`-e` into every worker). It calls the python sidecar in `apps/browser`
(`neopoke-browser.service`, loopback :7332), which runs jev-ultrafast: Jev picks
each operation and target from the page's element table; a text model writes
only what to type. Chrome runs headless as `neopoke-chrome.service` with CDP on
:9222, and browser-harness attaches in "cdp" mode via `BU_CDP_URL` (the
desktop chrome://inspect permission flow does not apply). The typing model is
`neopoke-textshim.service` (`neopoke textshim`, `internal/textshim`, :7333): an
OpenAI-compatible endpoint that answers via toolless pi on the `text_shim` model
from `models.yaml`, so the sidecar needs no key of its own. One browse runs at a time. Set an OpenRouter/OpenAI key in
`TEXT_MODEL_API_KEY`/`TEXT_MODEL_BASE_URL` (in `~/.neopoke/.env`) to replace
the shim.

The Chrome profile (`~/.neopoke/chrome-profile`) persists logins. Log into a
site once via DevTools (`ssh -N -L 9222:127.0.0.1:9222 neopoke`, then
`chrome://inspect` → Configure `localhost:9222` → inspect the tab; open a tab
with `curl -X PUT "http://localhost:9222/json/new?<url>"`). Workers then use
`fetch_as_user` (sidecar `POST /fetch`: a same-origin `fetch()` run inside the
profile, cookies included) for that site's pages and JSON APIs. jev-ultrafast
does not traverse shadow DOM, so on shadow-DOM apps like D2L prefer the API.

## Settings

`internal/settings/settings.go`: a `settings` key/value table with a typed catalogue
(`SETTINGS`): thread idle minutes, worker concurrency, notify room, D2L courses
and reminder/digest windows, memory recall cap. neo's `settings` tool and the
daemon API (`GET/PUT/DELETE /settings[/key]`) change them live; the daemon,
recipes and runner read them at use time. Rule of thumb: behaviour that is a
number, a list, or a switch is a setting; wording is a prompt; logic is code.

## Recipes and the scheduler

`internal/recipes/` are deterministic jobs (no model) run by the scheduler as
script jobs via wrappers in `deploy/scripts/` (each runs `neopoke recipe <name>`) (installed to
`~/.neopoke/scripts/` on deploy). `d2l-deadlines` polls D2L for due dates and
posts new/changed/due-soon items; the morning brief posts the week ahead. Schedules
live in the DB (`schedule_jobs`), managed through neo's `schedules` tool.

## Pieces

All under `apps/agent/internal/` unless noted.

- `matrix/` — zero-dep Matrix client-server API: `/sync` long-poll,
  send (markdown → HTML), join, typing, read receipts; and `LoadConfig`.
- `pirpc/` — spawns `pi --mode rpc`; prompt in, assistant reply out.
  pi carries auth, extensions, and session persistence.
- `daemon/daemon.go` — glue: owner allowlist, room→session map, `/new`, `/ping`, task relay, settings.
  `daemon/api.go` is the loopback API, `daemon/board.go` the board's.
- `fts/` — shared FTS5 query builder for memory and history.
- `db/`, `tz/`, `jev/`, `models/`, `envfile/` — the SQLite handle, Toronto time, the Jev
  client and decision log, the `models.yaml` reader, `~/.neopoke/.env`.
- `settings/`, `recipes/`, `scheduler/`, `artifacts/`, `history/`, `memory/`, `tasks/` — see sections above.
- `apps/agent/src/` (TypeScript, loaded by pi) — the manager and worker extensions,
  plus `artifacts/service.ts` and `scheduler/history.ts`, which they import.

## Config

`~/.neopoke/matrix.json`:

```json
{ "homeserver": "https://matrix.hanzpo.com", "userId": "@neopoke:hanzpo.com", "accessToken": "…", "deviceId": "…" }
```

Env: `NEOPOKE_HOME` (state dir), `NEOPOKE_OWNERS` (comma-separated MXIDs),
`NEOPOKE_WORKSPACE` (pi cwd), `NEOPOKE_WORKER_USER` (the user worker sessions run as).
The unit in `deploy/systemd/neopoke.service` sets them all.

## Run

Local: `cd apps/agent && go run ./cmd/neopoke daemon` (or `pnpm dev`). Tests:
`go test -race ./...` in `apps/agent`.

On the box it is a systemd service. Never kill it; restart it properly, which lets
running workers and the databases shut down:

```
ssh neopoke sudo systemctl restart neopoke
ssh neopoke systemctl status neopoke
ssh neopoke sudo tail -f /home/neo/.neopoke/daemon.log
```

A push to `main` restarts it as part of the deploy, which is the normal way for a
change to reach the box.

## Bot account

`@neopoke:hanzpo.com` on the Tuwunel homeserver. Created via
`tuwunel --execute "users create-user neopoke <pw>"` (run one-shot while the
service was briefly stopped, since RocksDB is single-writer). Access token
obtained through `/_matrix/client/v3/login` and stored in `matrix.json`.
