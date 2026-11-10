# Google (Gmail + Calendar)

neo reads Hanz's Gmail, leaves drafts, and manages his main calendar.
Scopes: `gmail.readonly`, `gmail.compose`, `calendar.events`. neo never sends mail.

## One-time setup (laptop)

1. Google Cloud Console → new project → enable **Gmail API** and **Google Calendar API**.
2. OAuth consent screen: External, then **Publish app** (publishing status "In production").
   Leave it unverified; Google shows an "unverified app" warning you click through once.
   Do not leave it in **Testing**: Google expires a Testing app's refresh tokens after 7 days,
   which is what took Gmail and Calendar down on Sep 28, 2026.
3. Credentials → Create OAuth client ID → **Desktop app** → download JSON → save as
   `~/.neopoke/google-client.json` on the laptop.
4. From the repo root:
   ```
   cd apps/agent && go run ./cmd/neopoke google-consent
   ```
   It opens the consent page, receives the code on a loopback port (PKCE), writes
   `~/.neopoke/google-token.json`, installs both files into `/home/neo/.neopoke/secrets/` on
   the box over `ssh neopoke` (mode 600, owner `neo`), checks the copies match, and asks the
   daemon's `/email/status` whether Google answers. No restart: the daemon rereads the token
   on every call. It exits non-zero, with the manual commands, if any step fails.
   `--no-install` only prints those commands.
5. `daemon.log` shows `google: connected (4 scopes)` on the next start. That line only means
   the files exist; `GET /email/status` is the real check (it refreshes the token).

Scopes: Gmail read, compose (drafts) and modify (only the board's archive button uses it: it
removes the INBOX label), and Calendar events. A token granted before modify was added keeps
working; archiving then only clears the mail from Today until the consent is run again.

## Where things live

| what | where | who can read |
|---|---|---|
| client id/secret | `/home/neo/.neopoke/secrets/google-client.json` | `neo` only |
| refresh token (+ cached access token) | `/home/neo/.neopoke/secrets/google-token.json` | `neo` only |
| code | `apps/agent/internal/google/{auth,gmail,calendar,consent}.go` | |
| calendar API | `GET /calendar/events?from=&to=&q=`, `GET/PATCH/DELETE /calendar/events/:id`, `POST /calendar/events` (with `neoKey` → idempotent upsert) | manager, recipes |
| email API | `GET /email/status`, `GET /email/search?q=`, `GET /email/messages/:id`, `GET /email/threads/:id`, `POST /email/drafts` (bearer token; drafts are audited) | manager only |

Workers never hold Google tokens. If a worker needs mail, the manager reads it and passes the
relevant text into the task goal.

## Revoking

Google Account → Security → Third-party access → remove the app. Then delete the two files
in the secrets dir. Token refresh fails closed: every Gmail/Calendar call fails with
"google token refresh failed (400): Token has been expired or revoked", and the scheduler
reports the proactive jobs failing once (not on every run) until the token is replaced.
