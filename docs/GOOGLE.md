# Google (Gmail + Calendar)

neo reads Hanz's Gmail, leaves drafts, and (phase 2) manages the main calendar.
Scopes: `gmail.readonly`, `gmail.compose`, `calendar.events`. neo never sends mail.

## One-time setup (laptop)

1. Google Cloud Console → new project → enable **Gmail API** and **Google Calendar API**.
2. OAuth consent screen: External, add yourself as a test user (unverified apps are fine for one user).
3. Credentials → Create OAuth client ID → **Desktop app** → download JSON → save as
   `~/.neopoke/google-client.json` on the laptop.
4. From the repo root:
   ```
   node --experimental-strip-types apps/agent/src/google/consent.ts
   ```
   It opens the consent page, receives the code on a loopback port (PKCE), writes
   `~/.neopoke/google-token.json`, and prints the one-liner that streams both files into
   `/home/neo/.neopoke/secrets/` on the box (mode 600, owner `neo`) and restarts the daemon.
5. `daemon.log` shows `google: connected (3 scopes)`.

## Where things live

| what | where | who can read |
|---|---|---|
| client id/secret | `/home/neo/.neopoke/secrets/google-client.json` | `neo` only |
| refresh token (+ cached access token) | `/home/neo/.neopoke/secrets/google-token.json` | `neo` only |
| code | `apps/agent/src/google/{auth,gmail,consent}.ts` | |
| calendar API | `GET /calendar/events?from=&to=&q=`, `GET/PATCH/DELETE /calendar/events/:id`, `POST /calendar/events` (with `neoKey` → idempotent upsert) | manager, recipes |
| email API | `GET /email/status`, `GET /email/search?q=`, `GET /email/messages/:id`, `GET /email/threads/:id`, `POST /email/drafts` (bearer token; drafts are audited) | manager only |

Workers never hold Google tokens. If a worker needs mail, the manager reads it and passes the
relevant text into the task goal.

## Revoking

Google Account → Security → Third-party access → remove the app. Then delete the two files
in the secrets dir. Token refresh fails closed: the tools report "not connected".
