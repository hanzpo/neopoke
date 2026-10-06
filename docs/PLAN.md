# Plan: opencode gatekeeper, ephemeral and durable tasks, agents board

Agreed with Hanz on 2026-10-05. Codex is cancelled; from here on the system runs on
two things: cheap OpenCode Go models, and Claude Code. When this is built, fold the
parts that are true into `ARCHITECTURE.md` and delete this file.

## The shape

```
Matrix ──► daemon ──► gatekeeper (pi, opencode-go model; today's "manager")
                         │ Jev: ephemeral or durable?
          ┌──────────────┴───────────────┐
          ▼                              ▼
   ephemeral task                  durable task
   pi worker, opencode-go          tmux window on EC2 (default) or the Mac
   headless, neo-worker            ├─ pane 0: interactive `claude`
   queued/running/done/failed      ├─ pane 1: shell
                                   └─ pane 2: optional dev server
                                   hooks ──► daemon API ──► Jev: what state?
                                   queued / working / blocker / done

agents.hanzpo.com (React, Cloudflare) ──► board API on the box via `tailscale serve`
```

## Decisions

- **Gatekeeper** = the existing manager, still a `pi --mode rpc` session per room, with
  its model moved to OpenCode Go. pi stays the harness.
- **Ephemeral tasks** = the existing pi workers, moved to OpenCode Go. Short and simple:
  due dates, lookups, reading a page, summarising mail. No tmux, no Claude.
- **Durable tasks** = hard reasoning, long coding, anything long running. One tmux window
  each, running Claude Code interactively. The gatekeeper drives it with
  `tmux send-keys`; Hanz can attach to the same window at any time.
- **Jev decides the kind** (`kind`: ephemeral | durable), and Hanz can override in the
  message ("make this durable"). Hanz picks the host; EC2 is the default.
- **Jev reads durable-task state.** Hooks say *when* something happened, Jev says *what*
  it means. Never parse the pane with regexes.
- **Access: full capability.** On EC2 durable sessions run as `ubuntu` (where Claude Code
  is installed and logged in) with `bypassPermissions` and a GitHub token for Hanz's
  repos. On the Mac they run as Hanz. Accepted risk (Hanz, 2026-10-05): `ubuntu` has
  passwordless sudo, so a session talked into something by injected content (an email,
  a web page) has root on the box. Ephemeral workers stay `neo-worker`.
- **Board is tailnet-only**: the static app is public, the API is reachable only through
  `tailscale serve`, and the API also checks a Google ID token for Hanz's email.
- **No concurrency cap on durable sessions**; the box is a t3a.xlarge (4 vCPU / 16 GB). The board's home page shows Claude and Go usage instead.
- Claude is used only through Claude Code itself. Nothing in pi calls Anthropic with the
  subscription login (`opus` provider removed).

## Phase 1: models (Codex out, OpenCode Go in) ✅ shipped 2026-10-05

- `models.yaml` (repo default, per-host override like `providers.yaml`): one entry per
  role: `gatekeeper`, `ephemeral`, `extract` (memory), `text_shim` (jev-ultrafast
  TYPE_TEXT). Every model call site reads its role from here instead of hardcoding
  `openai-codex/gpt-5.6-sol` (`memory/extract.ts`, `browser/text-shim.ts`, the router
  default, worker spawn).
- pi gets an `opencode-go` provider pointing at the OpenAI-compatible endpoint
  `https://opencode.ai/zen/go/v1`, key in `~neo/.neopoke/secrets/`.
- Picks: `opencode-go/glm-5.3-flash` for all four roles; fallback
  `opencode-go/mimo-v2.6-flash`. The DeepSeek models need "Global regions" in the Go
  workspace privacy settings (off). Never use `*-contributor` (Meta trains on prompts),
  `*-free`/`*-preview`/`*-exp` (may vanish), `gpt-5.6-luna` and `qwen3.8-flash`
  (tool-call reports).
- Router: drop `codex`, `codex-cli` and `opus`; default becomes the gatekeeper model.
  Coding and hard reasoning are no longer a routing choice inside one session: they are
  durable tasks.
- `scripts/models`: lists the models Go offers now, diffs against the last run, and
  prints the current role assignments. This is the repeatable "new models came out"
  step.
- `scripts/replay`: replays the last N real gatekeeper turns from history through one or
  more candidate models with the real tool definitions, and writes a side-by-side report
  (tool chosen, arguments valid, reply). Built, but the switch went ahead without a
  full run: Hanz prefers a sensible default over a long eval. Use it when a choice is
  genuinely in doubt; the seed of a proper eval later.

## Phase 2: durable tasks ✅ shipped 2026-10-06

- **Store**: `tasks` gains `kind` (ephemeral | durable), `host` (ec2 | mac), `tmux`
  (session:window), `claude_session_id`, `transcript_path`, `cwd`. Durable statuses on
  the board: queued, working (`running`), blocker (`blocked`), done; failed/stopped are
  kept but shown as done with a badge.
- **Launch** (`tasks/durable.ts`): create window `task-<id>` in tmux session `neo`, split
  shell and optional dev-server panes, start `claude --permission-mode bypassPermissions`
  in the task's cwd with a generated settings file that installs the hooks and the status
  line, then send the goal as the first prompt.
- **Hosts**: EC2 locally via `sudo -u ubuntu tmux` (one sudoers rule for `neo`); the Mac over SSH through
  Tailscale (`ssh hanzs-macbook-pro tmux ...`). Nothing on the Mac logs into Matrix. Mac
  unreachable: the task stays queued and Hanz is told. Needs Remote Login on the Mac and
  a key from the box.
- **Hooks → API**: `SessionStart` (record session id and transcript path),
  `UserPromptSubmit` (working), `Stop` and `Notification` (ask Jev). Hooks POST to a new
  per-task endpoint with a per-task token, over loopback on EC2 and over the tailnet from
  the Mac.
- **Jev questions**: on `Stop`, given Claude's last message: `state` = finished |
  needs_hanz | paused. On `Notification`: permission or question → blocker. Watchdog:
  no hook for N minutes while working → capture the pane and ask Jev whether it is stuck.
  Blocker → Matrix message with Claude's question; Hanz's answer (Matrix or board) is
  typed into the pane.
- **Gatekeeper tools**: `task_prompt` (type into Claude), `task_shell` (run in the shell
  pane), `task_dev` (start/stop the dev pane), `task_done`. Existing `tasks`, `stop` and
  `message` work for both kinds.
- **Box setup**: done 2026-10-05: t3a.xlarge (4 vCPU / 16 GB), 100 GB disk, `claude`
  installed and logged in as `ubuntu`. Still needed: GitHub token.

## Phase 3: board (agents.hanzpo.com) ✅ shipped 2026-10-06

- **API** in the daemon, served on the tailnet with `tailscale serve` at
  `https://neopoke.taila023d5.ts.net`: list tasks, task detail, transcript (tail of
  Claude's JSONL; worker events for ephemeral), and SSE for live updates. Actions: answer
  blocker, prompt Claude, run shell command, start/stop dev pane, mark done (kills the
  window), stop. Every request carries a Google ID token; the API checks it and the
  email allowlist. Every mutation goes to `audit.jsonl`.
- **App**: React + Vite on Cloudflare Workers static assets, same shape as econ371.
  Google sign-in in the browser. Kanban with four durable columns; ephemeral tasks in
  their own strip with simple indicators (running / done / failed). Task view: full
  transcript, reply box, shell box, copyable attach command
  (`ssh neopoke -t tmux attach -t neopoke-agent:task-42`).
- Needs from Hanz: a Google OAuth web client ID with `https://agents.hanzpo.com` as an
  origin; DNS for `agents.hanzpo.com` on Cloudflare.

## Phase 4: usage panel ✅ shipped 2026-10-06

- **Claude**: the status-line script installed into each durable session POSTs
  `rate_limits.five_hour` / `seven_day` (`used_percentage`, `resets_at`) to the daemon;
  the board shows the latest reading and when it was taken.
- **OpenCode Go**: show its own usage figures if Go exposes them; otherwise sum our token
  counts per model from pi's usage output against each model's allowance (5-hour 20%,
  weekly 50%, monthly 100%).

## Open items

- Mac host: needs Remote Login on the Mac and the box's `neo` SSH key authorised there,
  then one end-to-end durable task on the Mac.
- Board CI deploy: needs a `CLOUDFLARE_API_TOKEN` repo secret ("Edit Cloudflare Workers").
- When this is all true in `ARCHITECTURE.md` (it mostly is), delete this file.
