// Plumbing shared by the scheduler's recipes. Recipes are short-lived processes
// started by the scheduler, not code inside the daemon, so each one needs its own
// way to find the state directory, call the daemon's API and post to Matrix.
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { openDb } from "../lib/db.ts";

export { TZ, fmtDateTime, fmtClock, startOfDayTz } from "../lib/time.ts";

export const NEO = process.env.NEOPOKE_HOME ?? join(process.env.HOME ?? homedir(), ".neopoke");
export const DB_PATH = join(NEO, "neopoke.db");
const DAEMON_URL = process.env.NEOPOKE_DAEMON_URL ?? "http://127.0.0.1:7331";

/** Written by the deadline recipe, read by the morning brief: one definition, so the
 *  two processes cannot disagree about the columns. */
export const DEADLINES_DDL = `
  create table if not exists deadlines (
    id integer primary key autoincrement,
    course text not null, ou integer not null, kind text not null, key text not null,
    title text not null, due text not null, url text,
    first_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    last_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    reminded_at text,
    retired_at text,
    unique(course, kind, key)
  );`;

/** Duplicates Hanz already knows about, so a 3-hourly poll does not repeat itself. */
export const REPORTED_DDL = `
  create table if not exists reported_duplicates (
    neo_key text not null,
    duplicate_id text not null,
    reported_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    primary key (neo_key, duplicate_id)
  );`;

export function openStateDb() {
  return openDb(DB_PATH);
}

/** Call the daemon's loopback API. `actor` is recorded in the audit log, so a write
 *  made by a recipe is not filed under the manager. */
export async function daemonApi(actor: string, method: string, path: string, body?: unknown): Promise<any> {
  const token = readFileSync(join(NEO, ".api-token"), "utf8").trim();
  const headers: Record<string, string> = { authorization: `Bearer ${token}`, "x-neopoke-actor": actor };
  if (body !== undefined) headers["content-type"] = "application/json";
  const res = await fetch(DAEMON_URL + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(`${path}: ${data.error ?? data.message ?? res.status}`);
  return data;
}

/** Post a notice into a Matrix room.
 *
 *  Goes through the daemon so the message is recorded and handed to the manager on its
 *  next turn: a reminder Hanz can see but neo cannot is worse than no reminder, because
 *  he replies to it and neo has no idea what he means. Falls back to posting directly if
 *  the daemon is down, since a missed deadline is worse than a missing bit of context. */
export async function postMatrix(room: string, text: string, opts: { dryRun?: boolean; actor?: string } = {}): Promise<void> {
  if (opts.dryRun) {
    console.log("[dry-run] would post:\n" + text + "\n");
    return;
  }
  try {
    await daemonApi(opts.actor ?? "recipe", "POST", "/notify", { roomId: room, text, source: opts.actor ?? "recipe" });
    return;
  } catch (err) {
    console.error(`posting via the daemon failed (${(err as Error).message}); sending straight to Matrix`);
  }
  const mx = JSON.parse(readFileSync(join(NEO, "matrix.json"), "utf8")) as { homeserver: string; accessToken: string };
  const html = text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>")
    .replace(/\n/g, "<br/>");
  const res = await fetch(`${mx.homeserver}/_matrix/client/v3/rooms/${encodeURIComponent(room)}/send/m.room.message/${randomUUID()}`, {
    method: "PUT",
    headers: { authorization: `Bearer ${mx.accessToken}`, "content-type": "application/json" },
    body: JSON.stringify({ msgtype: "m.notice", body: text, format: "org.matrix.custom.html", formatted_body: html }),
  });
  if (!res.ok) throw new Error(`matrix send ${res.status}`);
}
