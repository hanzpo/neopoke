# neopoke backlog

Ordered by Hanz, 2026-09-21. Security work (0) lands before any email or
calendar token reaches the box. Items marked ✅ are done; ⏳ in progress.

## 0. Security baseline (before tokens)

- [x] Privilege split on the box: `neo` service user (daemon, sidecar, shim,
      manager sessions, secrets) and `neo-worker` user for worker sessions
      (spawned via a sudoers-limited `sudo -u neo-worker pi`). No sudo for
      either beyond that one rule. Workers cannot read `~neo/.neopoke/secrets/`.
- [x] Loopback API bearer token (per boot; manager only, workers never see it).
- [ ] Per-task capability token for integration calls from workers (with Gmail/Calendar).
- [x] Action audit log (`audit.jsonl`): manager API mutations + worker tool calls, with task id.
- [x] Persona trust boundaries (data ≠ instructions; confirm outward actions).
- [x] Jev injection score on triaged email (flagged mail is never surfaced as needing action).
- [x] CI refuses neo-authored commits that touch `deploy/` or `.github/`.
- [~] Separate GitHub identity for neo: Hanz decided to skip (2026-09-21). Accepted risk:
      a hijacked worker could author a commit as Hanz and change deploy/ or .github/.
- [~] Rotate the TypeSafe key: Hanz says not needed (free tier), dropped.
- [x] Secrets dir `/home/neo/.neopoke/secrets/` mode 700, files 600.

## 1. Email (Gmail, read + draft)

- [ ] Google OAuth client (Desktop app) — Hanz creates (`docs/GOOGLE.md`). Consent
      script + install one-liner are done; waiting on the client JSON.
- [x] Gmail integration in the daemon: search, read, thread, create draft;
      token refresh; scopes `gmail.readonly` + `gmail.compose`.
- [x] Manager tools `email_search`, `email_read`, `email_draft`.
- [ ] Worker read access via per-task capability token (only if a task needs it).

## 2. Calendar (Google, main calendar)

- [x] Calendar integration: list events, create/update/delete, keyed upsert for
      recipes; scope `calendar.events`.
- [x] Manager tools `calendar_events`, `calendar_add`, `calendar_update`, `calendar_delete`.

## 3. Proactive messages

- [x] Morning brief 08:00 ET: today's events, deadlines, emails needing action (`proactive brief`).
- [x] Email triage every 10 min: Jev `needs_action` + `urgency` + `kind` + injection;
      interrupts only for urgency=now, else folds into the brief (`proactive triage`).
- [x] Event reminders (`calendar.remind_minutes`, `proactive remind`).

## 4. Self-login for websites

- [x] Site credential store (`secrets/site-<site>.json`); `site_login` tool → sidecar
      `/login` drives username/password/Duo with DOM heuristics; Hanz approves the push.
- [x] Auto re-login: keepalive 401/403 → daemon `/sites/relogin`; D2L recipe retries after
      login; `sites.logins` setting maps site → hosts, login URL, done origin.
- [ ] Verify outline.uwaterloo.ca rides the same Duo SSO session (add to keepalive).

## 5. Deadlines → calendar

- [x] Course-website source for the deadline recipe (header-detected due column,
      unclosed-tag tolerant), URLs in `courses.sites`.
- [x] Sync deadlines into the main Google Calendar (idempotent by neoKey, updated on
      change, 1-day + 2-hour reminders; `deadlines.sync_calendar`).
- [x] Digest + due-soon posts live for D2L courses and public course pages.

## 6. Headless tools

- [ ] `deploy/toolbox.sh`: Blender, LibreOffice headless, pandoc, tectonic,
      ffmpeg, ImageMagick, tesseract, graphviz, python data libs, OpenSCAD.
- [ ] Worker persona: tools list and when to use which. Prove with a Blender
      render delivered to chat.
- [ ] Later: GPU spot-instance recipe for heavy renders.

## Backlog (unordered)

- [ ] Labels for the decisions log + eval fixtures + CI eval (self-improvement).
- [ ] Weekly improvement job proposing prompt/criteria PRs.
- [ ] Jobs pipeline: port `matrix-server/swejobs` sources + Jev fit filter.
- [ ] External uptime check (box-down detection), e.g. healthchecks.io.
- [ ] Playwright path for shadow-DOM sites where jev-ultrafast is blind.
- [ ] Scheduler: catch-up for missed runs. (Scripts now get NEOPOKE_HOME/NEOPOKE_REPO and read `.env` themselves.)
- [ ] Workers: kill leftover background processes when a task ends.
- [ ] Deploys skip on docs-only changes (paths filter).
- [ ] Add `outline.uwaterloo.ca` to keepalive once logged in.
