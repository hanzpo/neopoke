# neopoke architecture

Status: agreed 2026-09-17. Change this file before changing the shape of the code.

## One paragraph

A single daemon on EC2, built on pi's SDK, receives **events** from channels
(Discord now, Matrix later, terminal on the laptop) and from **cron**. Every
event becomes a turn in a pi session or a row in the **task table**. Model
calls go through a **router** that uses Jev to pick a provider per turn.
Deterministic work is done by **recipes**, never by an agent. Jev is the
decision layer everywhere a yes/no, a pick, or a score is needed; LLMs are
only used where text has to be produced or extracted.

```
 Discord   Matrix   terminal(pi)   cron   webhooks
    \        |          |           |        /
     +-------+----------+-----------+-------+
                        |  Event {source, thread, payload}
                 +------v-------+
                 |   daemon     |  pi AgentSessionRuntime
                 |  (EC2)       |  one session per thread
                 +--+---+---+---+
                    |   |   |
        +-----------+   |   +-----------+
        v               v               v
   router ext      tasks/worker      memory ext
   (Jev: route)    (SQLite queue)    (Jev: gate/rank)
        |               |
        v               v
   providers       recipes  --escalate-->  agent task
   gateway|        (typed, cron,           (browser sidecar,
   subprocess      fixtures)                PR with fix)
```

## Jev: where it is used

Jev (TypeSafe) answers typed questions over shared state: `choice`, `score`,
`boolean`. Calibrated probabilities, ~100-600 ms, $0.042 / M input tokens,
output free. We call it through Vercel AI Gateway (`typesafe-ai/jev`) with
`experimental_evaluate` from AI SDK 7. Several questions run in parallel in
one call against the same state, so every decision point below is **one
request**.

Rule: Jev decides, LLMs generate. Jev cannot emit strings, so extraction and
drafting stay on chat models.

| Decision point | Questions (one call) | Acts on |
|---|---|---|
| **Route a turn** | `route` choice over enabled providers; `new_task` bool; `background` bool ("will this take >1 min / many tool calls"); `complexity` score 3 levels | pick provider, reset context on new task, spawn task instead of answering inline, set effort/thinking level |
| **Filter a job posting** | `verdict` choice {apply, maybe, skip}; `fit` score 5 levels; `location_ok` bool; `level_ok` bool; `visa_ok` bool | post to Discord with fit score, or drop. Booleans are the explanation when it says skip |
| **Notify or hold** | `interrupt` bool ("worth pinging Hanz now"); `urgency` score {digest, today, now} | immediate DM vs. batched digest vs. silent log |
| **Memory write** | `has_fact` bool; `kind` choice {preference, fact, goal, ephemeral}; `supersedes` choice over top-k similar existing facts + `none` | store, replace, or ignore. Fact text itself comes from the LLM turn |
| **Memory recall** | per candidate fact: `relevant` score | rerank FTS5 hits before injecting into context |
| **Recipe failure triage** | `cause` choice {auth_expired, selector_changed, transient, site_down, unknown} | retry, re-login flow, spawn agent task with the recipe source, or alert |
| **Agent task verification** | `done` bool; `quality` score; `needs_input` bool | mark done, retry with feedback, or set blocked and ask in thread |
| **Stuck detection** | `progressing` bool over last N tool calls | escalate to a stronger provider or abort with budget note |
| **Action guard** | `in_scope` bool ("is this action what the user asked for") before send/submit/spend tools | allow, or pause and confirm in thread |
| **Reply gate (chat)** | `expects_reply` bool ("is Hanz asking, or thinking out loud") | respond vs. stay quiet |
| **Browser navigation** | handled inside jev-ultrafast (operation + target per step) | Python sidecar |

Every Jev call is logged to `decisions` with state hash, answers, and what
happened next. That table is the eval set. When Hanz clicks apply on a job
Jev scored `skip`, or ignores one scored `apply`, that is a label.

## Components

### Daemon (`apps/agent`)

- One Node process on EC2. pi `AgentSessionRuntime`, extensions loaded once.
- **Sessions** keyed by `(channel, thread)`. Idle TTL 45 min or `/new`.
  State: `{provider, sticky, harnessHandle, taskId?}`.
- **Event bus**: channels, cron, and the HTTP server all emit
  `Event {source, threadKey, payload, receivedAt}`. One handler.
- **Worker loop** in the same process for now, polling `tasks`. Split into a
  second process when a task ever starves chat.
- **HTTP** on loopback, exposed via `tailscale serve`: `/health`,
  `/apply/:jobId` (redirect + JSON for neosimplify), `/webhook/*`.

### Router (`packages/router`, pi extension)

- Registers provider `auto` via `pi.registerProvider()`. Works identically in
  interactive pi on the laptop and in the daemon.
- `providers.yaml` is the registry. Fields: `kind: gateway|subprocess|http`,
  `model` or `command`, `criteria` (Jev option description), `hosts`,
  `enabled`, `costTier`. Jev's `route` question is generated from enabled
  providers on this host.
- **Per-turn routing** for `gateway` targets (we own the messages array;
  switching is a resend). **Sticky** for `subprocess` targets (Claude Code,
  Codex own their context) until the subprocess returns or `/new`.
- Hysteresis: switch only if `p(new) - p(current) > 0.3`. Jev fires
  concurrently with the current provider; cancel and reissue on switch.
- `new_task = true` -> send summary + last 3 turns, not full history.
- Escalation: `progressing = false` or provider error -> reroute with the
  failing provider excluded.
- Commands: `/router list|add|disable|pin`. Pin bypasses Jev for the session.
- Claude access is API-key via gateway, or `claude -p` subprocess on hosts
  where Claude Code is logged in. Never subscription auth from our code.

### Tasks (`packages/db` + worker)

```
tasks(id, kind: script|agent, status: queued|running|blocked|done|failed,
      origin_thread, goal | recipe_id + input, provider, budget_usd,
      budget_seconds, needs: [browser, secret:d2l], result, error,
      created_at, started_at, finished_at)
task_events(task_id, ts, level, message)      -- streamed to the Discord thread
```

- Cron inserts rows. `spawn_task` tool inserts rows. Recipes chain by
  inserting rows.
- Each agent task gets a Discord thread. Messages in that thread go straight
  to the task's session (sticky, no router).
- `blocked` tasks post their question in the thread; next reply unblocks.
  Blocked > 24 h -> failed.
- Browser is a lease: one task holds it at a time.
- Workers can queue validated screenshots, rendered diagrams, and source-verified web images in per-task allowlisted artifact directories; the daemon uploads them to Matrix and cleans them after delivery (see `ARTIFACTS.md`).
- Workers read memory, never write it. The task's final summary is ingested
  by the main loop through the memory gate.

### Recipes (`packages/recipes`)

```ts
interface Recipe<I, O> {
  id: string;
  schedule?: string;              // cron; registered at startup
  needs: Need[];                  // browser, secret:*, network
  input: z.ZodType<I>; output: z.ZodType<O>;
  run(input: I, ctx: RecipeCtx): Promise<O>;   // throws typed RecipeError
  fixtures: string;               // offline test data
}
```

Initial set:

| id | kind | schedule | notes |
|---|---|---|---|
| `jobs.ashby` / `jobs.greenhouse` / `jobs.lever` | http | every 3 h | public JSON per company slug |
| `jobs.filter` | jev | chained | one Jev call per new job, writes `jobs.verdict` |
| `jobs.post` | discord | chained | posts `apply`/`maybe` with fit score and `/apply/:id` link |
| `jobs.tailor` | llm | on demand | rewrites stored answers for a job (the "Vercel spiel" feature); output cached per job |
| `d2l.deadlines` | http (ICS) or browser | every 6 h | diff -> `deadlines` table -> notify gate |
| `digest.daily` | jev + llm | 08:00 | collects held notifications, Jev picks what makes the cut, LLM writes the digest |

Failure path: typed error -> Jev `cause` -> retry / re-auth agent task /
`selector_changed` agent task that opens a PR with the fix and a new
fixture. Agent never edits production; CI runs recipe tests on the PR.

### Browser sidecar (`apps/browser`, Python)

- FastAPI over HTTP on loopback. `POST /goal` runs jev-ultrafast on a URL
  with a goal; `POST /script` runs a named Playwright script with stored
  `storageState`.
- Only used by: Workday scrapes, D2L if ICS is unavailable, re-login flows,
  and agent tasks that need a browser. Not on the hot path.
- Text generation for `TYPE_TEXT` steps goes through the gateway, not
  OpenRouter.

### Memory (`packages/memory`, pi extension)

- SQLite `facts(id, text, kind, source_thread, created_at, superseded_by,
  last_verified_at)` + FTS5. Add sqlite-vec only if FTS recall proves
  insufficient.
- After each assistant turn: LLM extracts candidate fact strings (cheap
  model, structured output); Jev gates each one (`has_fact`, `kind`,
  `supersedes`). Ephemeral facts get a TTL.
- Recall: FTS top-20 -> Jev `relevant` score -> inject top-5 as a system
  message. Cheap enough to run on every turn.

### Channels (`packages/channels`)

- Discord first. Fork the Discord plumbing from `pi-chat`, drop its per-channel
  micro-VMs. Threads map to sessions and tasks. A private `#ops` channel
  receives errors, budget overruns, blocked tasks, and deploy notices.
- Matrix later, same adapter interface. No iMessage (no Mac).
- Terminal is just interactive pi on the laptop with the same extensions.

### Data

SQLite via Drizzle, one file at `/data/neopoke.db`, streamed to S3 with
Litestream. Tables: `sessions`, `tasks`, `task_events`, `jobs`,
`deadlines`, `facts`, `decisions`, `notifications`, `secrets_meta`. Secrets
themselves in SOPS-encrypted `deploy/secrets.yaml` decrypted at start.

## Self-improvement loop

1. Every Jev decision and every user reaction lands in `decisions`.
2. `packages/jev/evals` holds labeled fixtures per question. CI runs them.
3. A weekly agent task diffs recent decisions against outcomes, proposes
   criteria wording changes, and opens a PR. Merging is manual.
4. Recipe fixes follow the same PR path.

Nothing self-modifies at runtime. The model changes code only through PRs.

## Current state (2026-09-21)

Live on the EC2 box: Matrix daemon (manager/worker split), Jev router, memory
+ history, background tasks with stop/steer, cron scheduler, browser sidecar
(jev-ultrafast + logged-in fetch + cookie keepalive), file/image delivery,
D2L deadline monitor for configured courses, runtime settings, watchdog +
deploy gates. Not yet: calendar/email, jobs pipeline, labels/evals, privilege
drop, CI path whitelist for bot commits.

## Build order inside neopoke

| Milestone | Delivers | Proves |
|---|---|---|
| M0 ✅ | daemon on pi RPC, Matrix (not Discord), auto thread boundaries, `decisions` log | plumbing, deploy loop |
| M1 ✅ | router with Jev route/new_task/complexity, `providers.yaml` (direct TypeSafe API) | talking to it is useful |
| M2a ✅ | manager/worker split: neo delegates to background pi workers (SQLite task table, stop/steer/blocked) | conversation never blocks |
| M2b | cron + jobs pipeline (`ashby/greenhouse/lever -> filter -> post`), `/apply/:id` | replaces the old jobs bot |
| M3 ✅ | memory: Jev-gated writes, deterministic remember override, Jev-reranked recall over all live facts (no embeddings needed at this scale), supersede history, neo tools | it remembers |
| M4a ✅ | browser sidecar (jev-ultrafast, headless Chrome, text shim) + worker `browse` tool | workers can drive sites |
| M4b | d2l recipe, failure triage + escalation | recipes heal |
| M5 | notify gate + daily digest, self-improvement PRs | proactive without being noisy |

## Decisions already made (do not relitigate without reason)

- pi is the harness; the daemon uses pi's SDK, not the TUI.
- Jev through Vercel AI Gateway, not the TypeSafe API directly, until there
  is a reason to.
- Build images on the box; no registry.
- Recipes are code. Agents write recipes; agents do not replace them.
- No subscription-auth hacks for Claude.
- SQLite until it hurts.
