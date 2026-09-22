// Recipe: watch D2L courses for deadlines and tell Hanz about new or changed ones.
//
// Runs as a scheduler script job (deploy/scripts/d2l-deadlines wraps it).
// Deterministic: no model. Reads courses/room/windows from the settings table,
// resolves them to org units via the enrollments API, pulls every dated item
// from a set of endpoints through the sidecar's logged-in fetch, stores them in
// the shared SQLite, diffs against last run, and posts changes to Matrix.
//
//   d2l-deadlines            # poll, post new/changed/due-soon
//   d2l-deadlines --digest   # post the next 7 days (for a morning schedule)
//   d2l-deadlines --dry-run  # print what would be posted, post nothing
import { existsSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { randomUUID } from "node:crypto";
import { SettingsStore } from "../settings/store.ts";
import { parseCoursePage, slug } from "./course-site.ts";

const HOME = process.env.HOME ?? homedir();
const NEO = process.env.NEOPOKE_HOME ?? join(HOME, ".neopoke");
const SIDECAR = process.env.NEOPOKE_BROWSER_URL ?? "http://127.0.0.1:7332";
const BASE = "https://learn.uwaterloo.ca";
const LE = process.env.NEOPOKE_D2L_LE ?? "1.97";
const LP = process.env.NEOPOKE_D2L_LP ?? "1.63";
const DIGEST = process.argv.includes("--digest");
const DRY = process.argv.includes("--dry-run");
const TZ = "America/Toronto";

interface Config {
  courses: string[]; // name prefixes, e.g. "ECON 371", "STAT 231"
  sites: { course: string; url: string }[]; // public course pages with deadline tables
  syncCalendar: boolean;
  room: string;
  remindHours: number;
  digestDays: number;
}

interface Item {
  course: string;
  ou: number;
  kind: string; // dropbox | quiz | content | calendar | checklist | discussion
  key: string; // stable id within course+kind
  title: string;
  due: string; // ISO
  url: string;
}

// ---- config + io -------------------------------------------------------------

function loadConfig(db: DatabaseSync): Config {
  const settings = new SettingsStore(join(NEO, "neopoke.db"));
  try {
    let courses = settings.get<string[]>("d2l.courses");
    let room = settings.get<string>("notify.room");
    // One-time migration from the old ~/.neopoke/d2l.json.
    if ((!courses.length || !room) && existsSync(join(NEO, "d2l.json"))) {
      const legacy = JSON.parse(readFileSync(join(NEO, "d2l.json"), "utf8")) as { courses?: string[]; room?: string };
      if (!courses.length && legacy.courses?.length) courses = settings.set("d2l.courses", legacy.courses) as string[];
      if (!room && legacy.room) room = settings.set("notify.room", legacy.room) as string;
    }
    const sites = settings
      .get<string[]>("courses.sites")
      .map((e) => e.split("|"))
      .filter((p) => p.length === 2 && /^https?:\/\//.test(p[1].trim()))
      .map(([course, url]) => ({ course: course.trim(), url: url.trim() }));
    if ((!courses.length && !sites.length) || !room)
      throw new Error("set d2l.courses or courses.sites, and notify.room (neo: settings set ...)");
    return {
      courses,
      sites,
      syncCalendar: settings.get<boolean>("deadlines.sync_calendar"),
      room,
      remindHours: settings.get<number>("d2l.remind_hours"),
      digestDays: settings.get<number>("d2l.digest_days"),
    };
  } finally {
    settings.close();
  }
  void db;
}

async function fetchAsHanz(path: string): Promise<{ status: number; text: string }> {
  const res = await fetch(`${SIDECAR}/fetch`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ url: BASE + path }),
  });
  const d = (await res.json()) as { status?: number; text?: string; error?: string };
  if (d.error) throw new Error(d.error);
  return { status: d.status ?? 0, text: d.text ?? "" };
}

async function json(path: string): Promise<unknown> {
  const r = await fetchAsHanz(path);
  if (r.status === 401 || r.status === 403) throw new Error(`D2L session expired (HTTP ${r.status}) — log in again via chrome://inspect`);
  try {
    return JSON.parse(r.text);
  } catch {
    throw new Error(`non-JSON from ${path} (HTTP ${r.status}): ${r.text.slice(0, 80)}`);
  }
}

async function postMatrix(room: string, text: string) {
  if (DRY) {
    console.log("[dry-run] would post:\n" + text);
    return;
  }
  const m = JSON.parse(readFileSync(join(NEO, "matrix.json"), "utf8")) as { homeserver: string; accessToken: string };
  const html = text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>")
    .replace(/\n/g, "<br/>");
  const res = await fetch(`${m.homeserver}/_matrix/client/v3/rooms/${encodeURIComponent(room)}/send/m.room.message/${randomUUID()}`, {
    method: "PUT",
    headers: { authorization: `Bearer ${m.accessToken}`, "content-type": "application/json" },
    body: JSON.stringify({ msgtype: "m.notice", body: text, format: "org.matrix.custom.html", formatted_body: html }),
  });
  if (!res.ok) throw new Error(`matrix send ${res.status}`);
}

/** Mirror upcoming deadlines into Google Calendar through the daemon (idempotent by neoKey). */
async function syncCalendar(
  items: { course: string; kind: string; key: string; title: string; due: string; url: string | null }[],
): Promise<string> {
  const tokenFile = join(NEO, ".api-token");
  if (!existsSync(tokenFile)) return "calendar: no api token";
  const token = readFileSync(tokenFile, "utf8").trim();
  const api = process.env.NEOPOKE_DAEMON_URL ?? "http://127.0.0.1:7331";
  const counts = { created: 0, updated: 0, unchanged: 0, failed: 0 };
  for (const it of items) {
    if (DRY) {
      console.log(`[dry-run] would sync to calendar: ${it.course} — ${it.title} @ ${it.due}`);
      continue;
    }
    try {
      const res = await fetch(`${api}/calendar/events`, {
        method: "POST",
        headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
        body: JSON.stringify({
          summary: /\b(exam|midterm|final|test|lecture|tutorial)\b/i.test(it.title)
            ? `${it.course}: ${it.title}`
            : `${it.course}: ${it.title} due`,
          start: it.due,
          end: new Date(new Date(it.due).getTime() + 15 * 60_000).toISOString(),
          description: `${it.url ?? ""}\n\n(added by neo from ${it.kind === "site" ? "the course website" : "D2L"})`,
          reminderMinutes: [1440, 120],
          neoKey: `deadline:${it.course}:${it.kind}:${it.key}`,
        }),
      });
      const data: any = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error ?? String(res.status));
      counts[(data.action as keyof typeof counts) ?? "unchanged"]++;
    } catch (err) {
      counts.failed++;
      console.error(`calendar sync failed for ${it.course} ${it.title}: ${(err as Error).message}`);
    }
  }
  return `calendar: ${counts.created} created, ${counts.updated} updated, ${counts.unchanged} unchanged${counts.failed ? `, ${counts.failed} failed` : ""}`;
}

/** Ask the daemon to re-login a host (it holds the credentials); resolves when the login attempt finished. */
async function relogin(host: string): Promise<void> {
  const token = readFileSync(join(NEO, ".api-token"), "utf8").trim();
  const api = process.env.NEOPOKE_DAEMON_URL ?? "http://127.0.0.1:7331";
  const res = await fetch(`${api}/sites/login`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify({ host }),
    signal: AbortSignal.timeout(180_000),
  });
  const data: any = await res.json().catch(() => ({}));
  if (!res.ok || !data.ok) throw new Error(`re-login failed: ${data.message ?? data.error ?? res.status}`);
}

/** Remove calendar events for retired deadlines (by neoKey). */
async function unsyncCalendar(items: Item[]): Promise<string> {
  const tokenFile = join(NEO, ".api-token");
  if (!existsSync(tokenFile)) return "calendar: no api token";
  const token = readFileSync(tokenFile, "utf8").trim();
  const api = process.env.NEOPOKE_DAEMON_URL ?? "http://127.0.0.1:7331";
  let removed = 0;
  for (const it of items) {
    if (DRY) {
      console.log(`[dry-run] would remove from calendar: ${it.course} — ${it.title}`);
      continue;
    }
    try {
      const res = await fetch(`${api}/calendar/events?neoKey=${encodeURIComponent(`deadline:${it.course}:${it.kind}:${it.key}`)}`, {
        method: "DELETE",
        headers: { authorization: `Bearer ${token}` },
      });
      if (res.ok) removed++;
    } catch (err) {
      console.error(`calendar unsync failed for ${it.title}: ${(err as Error).message}`);
    }
  }
  return `calendar: ${removed} removed`;
}

// ---- D2L sources --------------------------------------------------------------
// Each source lists (kind, path, extractor). Extractors are defensive: D2L
// varies by version and by what a course actually uses.

type Extract = (ou: number, course: string, data: any) => Item[];

const iso = (s: unknown): string | null => {
  if (typeof s !== "string" || !s) return null;
  const d = new Date(s);
  return Number.isNaN(d.getTime()) ? null : d.toISOString();
};

const sources: { kind: string; path: (ou: number) => string; extract: Extract }[] = [
  {
    kind: "dropbox",
    path: (ou) => `/d2l/api/le/${LE}/${ou}/dropbox/folders/`,
    extract: (ou, course, data) =>
      (Array.isArray(data) ? data : []).flatMap((f: any) => {
        const due = iso(f.DueDate);
        return due
          ? [
              {
                course,
                ou,
                kind: "dropbox",
                key: String(f.Id),
                title: String(f.Name ?? "assignment"),
                due,
                url: `${BASE}/d2l/lms/dropbox/user/folder_submit_files.d2l?ou=${ou}&db=${f.Id}`,
              },
            ]
          : [];
      }),
  },
  {
    kind: "quiz",
    path: (ou) => `/d2l/api/le/${LE}/${ou}/quizzes/`,
    extract: (ou, course, data) => {
      const list = Array.isArray(data) ? data : (data?.Objects ?? []);
      return list.flatMap((q: any) => {
        const due = iso(q.DueDate) ?? iso(q.EndDate);
        return due
          ? [
              {
                course,
                ou,
                kind: "quiz",
                key: String(q.QuizId ?? q.Id),
                title: String(q.Name ?? "quiz"),
                due,
                url: `${BASE}/d2l/lms/quizzing/user/quiz_summary.d2l?ou=${ou}&qi=${q.QuizId ?? q.Id}`,
              },
            ]
          : [];
      });
    },
  },
  {
    kind: "content",
    path: (ou) => `/d2l/api/le/${LE}/${ou}/content/toc`,
    extract: (ou, course, data) => {
      const out: Item[] = [];
      const walk = (node: any) => {
        if (!node || typeof node !== "object") return;
        for (const t of node.Topics ?? []) {
          const due = iso(t.DueDate) ?? iso(t.EndDate);
          if (due)
            out.push({
              course,
              ou,
              kind: "content",
              key: String(t.TopicId ?? t.Id),
              title: String(t.Title ?? "content"),
              due,
              url: `${BASE}/d2l/le/content/${ou}/viewContent/${t.TopicId ?? t.Id}/View`,
            });
        }
        for (const m of node.Modules ?? []) {
          const due = iso(m.DueDate) ?? iso(m.EndDate);
          if (due)
            out.push({
              course,
              ou,
              kind: "content",
              key: `m${m.ModuleId ?? m.Id}`,
              title: String(m.Title ?? "module"),
              due,
              url: `${BASE}/d2l/le/content/${ou}/Home`,
            });
          walk(m);
        }
      };
      walk(data);
      return out;
    },
  },
  {
    kind: "calendar",
    // Date-range endpoint (the /upcoming/ one is a 404 on this D2L). Keep events
    // that are tied to a quiz/assignment/etc., or whose title reads like a
    // deadline; skip the institutional academic calendar (drop dates, holidays).
    path: (ou) => {
      const from = new Date(Date.now() - 86_400_000).toISOString();
      const to = new Date(Date.now() + 150 * 86_400_000).toISOString();
      return `/d2l/api/le/${LE}/${ou}/calendar/events/?startDateTime=${encodeURIComponent(from)}&endDateTime=${encodeURIComponent(to)}`;
    },
    extract: (ou, course, data) =>
      (Array.isArray(data) ? data : []).flatMap((e: any) => {
        const title = String(e.Title ?? "").trim();
        const entity = String(e.AssociatedEntity?.AssociatedEntityType ?? "");
        // Quizzes and assignments have their own sources with real due dates; their
        // calendar entries include "opens"/"closes" events that are not deadlines.
        if (/Quizzing|Dropbox/i.test(entity)) return [];
        const linked = Boolean(e.IsAssociatedWithEntity || entity);
        const deadlineish = /\b(due|deadline|exam|midterm|final|test|quiz|assignment|project|lab|submission|hand[- ]?in)\b/i.test(title);
        if (!linked && !deadlineish) return [];
        const due = iso(e.EndDateTime) ?? iso(e.StartDateTime) ?? iso(e.EndDay) ?? iso(e.StartDay);
        if (!due) return [];
        return [
          {
            course,
            ou,
            kind: "calendar",
            key: String(e.CalendarEventId),
            title: title || "event",
            due,
            url: `${BASE}/d2l/le/calendar/${ou}/event/${e.CalendarEventId}/detailsview`,
          },
        ];
      }),
  },
];

// ---- store ---------------------------------------------------------------------

class Store {
  db: DatabaseSync;
  constructor() {
    this.db = new DatabaseSync(join(NEO, "neopoke.db"));
    this.db.exec(`
      pragma busy_timeout = 5000;
      pragma journal_mode = wal;
      create table if not exists deadlines (
        id integer primary key autoincrement,
        course text not null, ou integer not null, kind text not null, key text not null,
        title text not null, due text not null, url text,
        first_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        last_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        reminded_at text,
        unique(course, kind, key)
      );
    `);
    try {
      this.db.exec("alter table deadlines add column retired_at text");
    } catch {
      /* column exists */
    }
  }
  /** Site items no longer on their page (e.g. commented out again) are retired; returns the retired rows. */
  retireMissing(course: string, kind: string, liveKeys: string[]): (Item & { id: number })[] {
    const rows = this.db
      .prepare("select * from deadlines where course = ? and kind = ? and retired_at is null")
      .all(course, kind) as unknown as (Item & { id: number })[];
    const gone = rows.filter((r) => !liveKeys.includes(r.key));
    const mark = this.db.prepare("update deadlines set retired_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ?");
    for (const r of gone) mark.run(r.id);
    return gone;
  }
  upsert(it: Item): "new" | "changed" | "same" {
    const prev = this.db
      .prepare("select id, due, title from deadlines where course=? and kind=? and key=?")
      .get(it.course, it.kind, it.key) as { id: number; due: string; title: string } | undefined;
    this.db
      .prepare("update deadlines set retired_at = null where course=? and kind=? and key=? and retired_at is not null")
      .run(it.course, it.kind, it.key);
    if (!prev) {
      this.db
        .prepare("insert into deadlines (course,ou,kind,key,title,due,url) values (?,?,?,?,?,?,?)")
        .run(it.course, it.ou, it.kind, it.key, it.title, it.due, it.url);
      return "new";
    }
    const changed = prev.due !== it.due;
    this.db
      .prepare(
        "update deadlines set title=?, due=?, url=?, last_seen=strftime('%Y-%m-%dT%H:%M:%fZ','now'), reminded_at=case when due<>? then null else reminded_at end where id=?",
      )
      .run(it.title, it.due, it.url, it.due, prev.id);
    return changed ? "changed" : "same";
  }
  dueSoon(hours: number): Item[] {
    const until = new Date(Date.now() + hours * 3_600_000).toISOString();
    const now = new Date().toISOString();
    return this.db
      .prepare("select * from deadlines where retired_at is null and due > ? and due <= ? and reminded_at is null order by due")
      .all(now, until) as unknown as Item[];
  }
  markReminded(it: Item) {
    this.db
      .prepare("update deadlines set reminded_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') where course=? and kind=? and key=?")
      .run(it.course, it.kind, it.key);
  }
  future(days = 120): (Item & { url: string | null })[] {
    const until = new Date(Date.now() + days * 86_400_000).toISOString();
    return this.db
      .prepare("select * from deadlines where retired_at is null and due > strftime('%Y-%m-%dT%H:%M:%fZ','now') and due <= ? order by due")
      .all(until) as unknown as (Item & { url: string | null })[];
  }
  upcoming(days: number): Item[] {
    const until = new Date(Date.now() + days * 86_400_000).toISOString();
    return this.db
      .prepare("select * from deadlines where retired_at is null and due > strftime('%Y-%m-%dT%H:%M:%fZ','now') and due <= ? order by due")
      .all(until) as unknown as Item[];
  }
}

// ---- main ----------------------------------------------------------------------

const fmt = (d: string) =>
  new Date(d).toLocaleString("en-US", {
    timeZone: TZ,
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
const line = (it: Item) => `• **${it.course}** — ${it.title} — ${fmt(it.due)}`;

async function main() {
  const store = new Store();
  const cfg = loadConfig(store.db);
  const short = (n: string) => n.replace(/\s+-\s+.*$/, "");
  if (DRY) store.db.exec("begin");
  const collected: Item[] = [];
  const problems: string[] = [];
  const siteKeys = new Map<string, string[]>(); // course -> keys currently on its page (pages that failed to load are absent)

  // Source A: public course websites (no login; survives a dead D2L session).
  for (const site of cfg.sites) {
    try {
      const res = await fetch(site.url, {
        headers: { "user-agent": "neopoke/1 (+deadline monitor)" },
        signal: AbortSignal.timeout(20_000),
      });
      if (!res.ok) throw new Error(`http ${res.status}`);
      const items = parseCoursePage(await res.text());
      collected.push(
        ...items.map((it) => ({
          course: site.course,
          ou: 0,
          kind: "site",
          key: slug(it.title),
          title: it.title,
          due: it.due,
          url: site.url,
        })),
      );
      siteKeys.set(
        site.course,
        items.map((it) => slug(it.title)),
      );
      if (!items.length) problems.push(`${site.course}/site: no deadline table found`);
    } catch (err) {
      problems.push(`${site.course}/site: ${(err as Error).message.slice(0, 80)}`);
    }
  }

  // Source B: D2L (needs the logged-in browser session).
  let targets: { Id: number; Name: string }[] = [];
  if (cfg.courses.length) {
    try {
      const enrollments = () =>
        json(`/d2l/api/lp/${LP}/enrollments/myenrollments/?orgUnitTypeId=3&isActive=true`) as Promise<{
          Items: { OrgUnit: { Id: number; Name: string } }[];
        }>;
      let enr: { Items: { OrgUnit: { Id: number; Name: string } }[] };
      try {
        enr = await enrollments();
      } catch (err) {
        if (!/session expired/.test((err as Error).message) || DRY) throw err;
        console.log("d2l session expired; asking the daemon to log in again");
        await relogin("learn.uwaterloo.ca");
        enr = await enrollments();
      }
      targets = enr.Items.map((i) => i.OrgUnit).filter((o) => cfg.courses.some((c) => o.Name.startsWith(c)));
      if (targets.length === 0) problems.push(`d2l: none of ${cfg.courses.join(", ")} found among active enrollments`);
    } catch (err) {
      if (!cfg.sites.length) throw err;
      problems.push(`d2l: ${(err as Error).message.slice(0, 80)}`);
    }
  }
  for (const o of targets) {
    for (const s of sources) {
      try {
        const data = await json(s.path(o.Id));
        collected.push(...s.extract(o.Id, short(o.Name), data));
      } catch (err) {
        const msg = (err as Error).message;
        if (/session expired/.test(msg)) throw err;
        problems.push(`${short(o.Name)}/${s.kind}: ${msg.slice(0, 80)}`);
      }
    }
  }

  // Dedupe across sources: a quiz shows up in the quiz list and as calendar events.
  const seen = new Set<string>();
  const found: Item[] = [];
  for (const it of [...collected.filter((i) => i.kind !== "calendar"), ...collected.filter((i) => i.kind === "calendar")]) {
    const sig = `${it.course}|${it.title.toLowerCase().replace(/\s+/g, " ")}|${it.due.slice(0, 16)}`;
    if (seen.has(sig)) continue;
    seen.add(sig);
    found.push(it);
  }

  if (DIGEST) {
    for (const it of found) store.upsert(it);
    const up = store.upcoming(cfg.digestDays);
    await postMatrix(
      cfg.room,
      up.length
        ? `📅 Due in the next ${cfg.digestDays} days:\n${up.map(line).join("\n")}`
        : `📅 Nothing due in the next ${cfg.digestDays} days.`,
    );
    console.log(`digest: ${up.length} item(s)`);
    if (cfg.syncCalendar) console.log(await syncCalendar(store.future()));
    if (DRY) store.db.exec("rollback");
    return;
  }

  const fresh: Item[] = [];
  const changed: Item[] = [];
  const nowIso = new Date().toISOString();
  for (const it of found) {
    const r = store.upsert(it);
    if (it.due <= nowIso) continue; // record history quietly; only announce what is still ahead
    if (r === "new") fresh.push(it);
    else if (r === "changed") changed.push(it);
  }
  // Items that disappeared from a page that loaded fine (e.g. commented out as tentative) are retired.
  const retired: Item[] = [];
  for (const [course, keys] of siteKeys) retired.push(...store.retireMissing(course, "site", keys));
  const soon = store.dueSoon(cfg.remindHours);
  const parts: string[] = [];
  if (fresh.length) parts.push(`🆕 New deadlines:\n${fresh.map(line).join("\n")}`);
  if (changed.length) parts.push(`✏️ Changed deadlines:\n${changed.map(line).join("\n")}`);
  if (soon.length) parts.push(`⏰ Due within ${cfg.remindHours}h:\n${soon.map(line).join("\n")}`);
  if (retired.length) parts.push(`🗑️ No longer listed (removed from the calendar):\n${retired.map(line).join("\n")}`);
  if (parts.length) {
    await postMatrix(cfg.room, parts.join("\n\n"));
    for (const it of soon) store.markReminded(it);
  }
  console.log(
    `scanned ${targets.length} D2L course(s) + ${cfg.sites.length} site(s): ${found.length} dated item(s), ${fresh.length} new, ${changed.length} changed, ${soon.length} due soon${problems.length ? `; skipped: ${problems.join("; ")}` : ""}`,
  );
  if (cfg.syncCalendar) {
    console.log(await syncCalendar(store.future()));
    if (retired.length) console.log(await unsyncCalendar(retired));
  }
  if (DRY) store.db.exec("rollback");
}

main().catch((err) => {
  console.error("d2l-deadlines failed:", (err as Error).message);
  process.exit(1);
});
