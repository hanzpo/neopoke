# neopoke daemon (M0)

Bridges Matrix to pi (with the neopoke router loaded as a pi extension).
Each Matrix room is its own pi RPC session; the bot only acts on messages from
configured owners; encrypted rooms are skipped (this client has no E2EE).

## Why it runs on the laptop, not EC2

pi's model auth is subscription OAuth (Claude + Codex), which must not run on a
server. So the always-on daemon runs on the laptop, where pi is logged in, and
connects **out** to the Matrix homeserver — no inbound needed, works behind NAT.
Moving it to EC2 later means putting an API key (Anthropic or AI Gateway) on the
box and routing through that instead.

## Pieces

- `matrix/client.ts` — zero-dep Matrix client-server API: `/sync` long-poll,
  send (markdown → HTML), join, typing, read receipts.
- `rpc/pi-rpc.ts` — spawns `pi --mode rpc`; prompt in, assistant reply out.
  pi carries auth, extensions, and session persistence.
- `daemon/index.ts` — glue: owner allowlist, room→session map, `/new`, `/ping`.

## Config

`~/.neopoke/matrix.json`:

```json
{ "homeserver": "https://matrix.hanzpo.com", "userId": "@neopoke:hanzpo.com", "accessToken": "…", "deviceId": "…" }
```

Env: `NEOPOKE_OWNERS` (comma-separated MXIDs, default `@hanz:hanzpo.com`),
`NEOPOKE_WORKSPACE` (pi cwd, default `~/.neopoke/workspace`).

## Run

Local: `pnpm --filter @neopoke/agent daemon`

Persistent (macOS launchd, keeps alive + restarts):
`~/Library/LaunchAgents/com.neopoke.daemon.plist` runs `~/.neopoke/run-daemon.sh`.
Logs at `~/.neopoke/daemon.log`. Control:

```
launchctl load   ~/Library/LaunchAgents/com.neopoke.daemon.plist   # start
launchctl unload ~/Library/LaunchAgents/com.neopoke.daemon.plist   # stop
```

## Bot account

`@neopoke:hanzpo.com` on the Tuwunel homeserver. Created via
`tuwunel --execute "users create-user neopoke <pw>"` (run one-shot while the
service was briefly stopped, since RocksDB is single-writer). Access token
obtained through `/_matrix/client/v3/login` and stored in `matrix.json`.
