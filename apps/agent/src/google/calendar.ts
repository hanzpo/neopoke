// Google Calendar on Hanz's main calendar. Events neo creates carry a `neo:` marker in
// extendedProperties so recipes (deadline sync) can update rather than duplicate.
import type { GoogleAuth } from "./auth.ts";

const BASE = "https://www.googleapis.com/calendar/v3/calendars/primary";
export const TZ = "America/Toronto";

export interface EventInput {
  summary: string;
  /** ISO datetime (with offset) or YYYY-MM-DD for an all-day event */
  start: string;
  /** ISO datetime or YYYY-MM-DD; defaults to start + 1h (or same day for all-day) */
  end?: string;
  description?: string;
  location?: string;
  /** minutes before start for a popup reminder; omit for calendar default */
  reminderMinutes?: number[];
  /** stable id for idempotent upserts by recipes (e.g. "d2l:ECON371:quiz1") */
  neoKey?: string;
}

export interface EventOut {
  id: string;
  summary: string;
  start: string;
  end: string;
  /** ISO instants (all-day events: local midnight in Toronto) */
  startAt: string;
  endAt: string;
  allDay: boolean;
  location: string;
  description: string;
  link: string;
  neoKey: string | null;
}

const isDate = (s: string) => /^\d{4}-\d{2}-\d{2}$/.test(s);

/** Two titles that mean the same event: "CS 240: Assignment 1 due" and "cs240 assignment 1". */
export function normalizeSummary(summary: string): string {
  return summary
    .toLowerCase()
    .replace(/\bdue\b|\bdeadline\b/g, " ")
    .replace(/[^a-z0-9]+/g, " ")
    .replace(/\b([a-z]{2,4}) (\d{3})\b/g, "$1$2") // "cs 240" and "cs240" name the same course
    .trim()
    .replace(/\s+/g, " ");
}

export function toEventTime(s: string): { date?: string; dateTime?: string; timeZone?: string } {
  if (isDate(s)) return { date: s };
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) throw new Error(`bad datetime: ${s}`);
  return { dateTime: d.toISOString(), timeZone: TZ };
}

export function defaultEnd(start: string): string {
  if (isDate(start)) return start;
  return new Date(new Date(start).getTime() + 3600_000).toISOString();
}

export function fmtTime(t: { date?: string; dateTime?: string } | undefined): string {
  if (!t) return "";
  if (t.date) return t.date;
  return new Date(t.dateTime!).toLocaleString("en-CA", {
    timeZone: TZ,
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
}

function toIso(t: { date?: string; dateTime?: string } | undefined): string {
  if (!t) return "";
  if (t.dateTime) return new Date(t.dateTime).toISOString();
  return t.date ? startOfDayTz(t.date).toISOString() : "";
}

function tzParts(d: Date, tz = TZ) {
  const p = Object.fromEntries(
    new Intl.DateTimeFormat("en-CA", {
      timeZone: tz,
      hourCycle: "h23",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    })
      .formatToParts(d)
      .filter((x) => x.type !== "literal")
      .map((x) => [x.type, Number(x.value)]),
  );
  return p as { year: number; month: number; day: number; hour: number; minute: number; second: number };
}

/** Local midnight in Toronto for a YYYY-MM-DD (or the day containing an instant), as a UTC instant. */
export function startOfDayTz(dayOrInstant: string | Date, tz = TZ): Date {
  let y: number, m: number, d: number;
  if (typeof dayOrInstant === "string" && /^\d{4}-\d{2}-\d{2}$/.test(dayOrInstant))
    [y, m, d] = dayOrInstant.split("-").map(Number) as [number, number, number];
  else {
    const p = tzParts(typeof dayOrInstant === "string" ? new Date(dayOrInstant) : dayOrInstant, tz);
    [y, m, d] = [p.year, p.month, p.day];
  }
  const guess = Date.UTC(y, m - 1, d);
  const p = tzParts(new Date(guess), tz);
  const offset = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - guess;
  return new Date(guess - offset);
}

/** Wall-clock time in a zone -> UTC instant (DST-aware, good enough away from the transition hour). */
export function zonedTimeToIso(y: number, m: number, d: number, h = 0, mi = 0, tz = TZ): string {
  const guess = Date.UTC(y, m - 1, d, h, mi);
  const p = tzParts(new Date(guess), tz);
  const offset = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - guess;
  return new Date(guess - offset).toISOString();
}

export function toOut(e: any): EventOut {
  return {
    id: e.id,
    summary: e.summary ?? "(no title)",
    start: fmtTime(e.start),
    end: fmtTime(e.end),
    startAt: toIso(e.start),
    endAt: toIso(e.end),
    allDay: Boolean(e.start?.date),
    location: e.location ?? "",
    description: e.description ?? "",
    link: e.htmlLink ?? "",
    neoKey: e.extendedProperties?.private?.neoKey ?? null,
  };
}

export function toBody(input: EventInput): Record<string, unknown> {
  const body: Record<string, unknown> = {
    summary: input.summary,
    start: toEventTime(input.start),
    end: toEventTime(input.end ?? defaultEnd(input.start)),
  };
  if (input.description !== undefined) body.description = input.description;
  if (input.location !== undefined) body.location = input.location;
  if (input.reminderMinutes)
    body.reminders = { useDefault: false, overrides: input.reminderMinutes.map((m) => ({ method: "popup", minutes: m })) };
  if (input.neoKey) body.extendedProperties = { private: { neoKey: input.neoKey } };
  return body;
}

export class Calendar {
  private auth: GoogleAuth;
  constructor(auth: GoogleAuth) {
    this.auth = auth;
  }

  /** Events between two ISO instants (or dates), expanded recurrences, ordered by start. */
  async list(timeMin: string, timeMax: string, q?: string, max = 50): Promise<EventOut[]> {
    const params = new URLSearchParams({
      timeMin: new Date(timeMin).toISOString(),
      timeMax: new Date(timeMax).toISOString(),
      singleEvents: "true",
      orderBy: "startTime",
      maxResults: String(Math.min(250, max)),
    });
    if (q) params.set("q", q);
    const r = await this.auth.api(`${BASE}/events?${params}`);
    return (r.items ?? []).map(toOut);
  }

  async get(id: string): Promise<EventOut> {
    return toOut(await this.auth.api(`${BASE}/events/${encodeURIComponent(id)}`));
  }

  async create(input: EventInput): Promise<EventOut> {
    return toOut(
      await this.auth.api(`${BASE}/events`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify(toBody(input)),
      }),
    );
  }

  /** Partial update; only given fields change. */
  async update(id: string, patch: Partial<EventInput>): Promise<EventOut> {
    const body: Record<string, unknown> = {};
    if (patch.summary !== undefined) body.summary = patch.summary;
    if (patch.description !== undefined) body.description = patch.description;
    if (patch.location !== undefined) body.location = patch.location;
    if (patch.start !== undefined) body.start = toEventTime(patch.start);
    if (patch.end !== undefined) body.end = toEventTime(patch.end);
    else if (patch.start !== undefined) body.end = toEventTime(defaultEnd(patch.start));
    if (patch.reminderMinutes)
      body.reminders = { useDefault: false, overrides: patch.reminderMinutes.map((m) => ({ method: "popup", minutes: m })) };
    if (patch.neoKey) body.extendedProperties = { private: { neoKey: patch.neoKey } };
    return toOut(
      await this.auth.api(`${BASE}/events/${encodeURIComponent(id)}`, {
        method: "PATCH",
        headers: { "content-type": "application/json" },
        body: JSON.stringify(body),
      }),
    );
  }

  async remove(id: string): Promise<void> {
    const token = await this.auth.token();
    const res = await fetch(`${BASE}/events/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: { authorization: `Bearer ${token}` },
    });
    if (!res.ok && res.status !== 410) throw new Error(`calendar delete ${res.status}`);
  }

  /** Find the event neo created under this key, if any (used by recipes for idempotent sync). */
  async findByKey(neoKey: string): Promise<EventOut | null> {
    const params = new URLSearchParams({
      privateExtendedProperty: `neoKey=${neoKey}`,
      singleEvents: "true",
      maxResults: "2",
      showDeleted: "false",
    });
    const r = await this.auth.api(`${BASE}/events?${params}`);
    const e = (r.items ?? [])[0];
    return e ? toOut(e) : null;
  }

  /** Create or update by key. Returns the event and whether it changed. */
  /** Find an entry Hanz made himself that means the same thing as one neo is about to add.
   *  Without this, neo's copy lands next to his and he gets two reminders at two different
   *  times for one deadline, which is what happened with CS 240 Assignment 1. */
  async findAdoptable(summary: string, start: string, windowDays = 5): Promise<EventOut | null> {
    const at = new Date(start).getTime();
    const from = new Date(at - windowDays * 86400_000).toISOString();
    const to = new Date(at + windowDays * 86400_000).toISOString();
    const wanted = normalizeSummary(summary);
    const candidates = await this.list(from, to, undefined, 100);
    return candidates.find((e) => !e.neoKey && normalizeSummary(e.summary) === wanted) ?? null;
  }

  async upsert(input: EventInput & { neoKey: string }): Promise<{
    event: EventOut;
    action: "created" | "updated" | "unchanged" | "adopted" | "duplicate";
    previous?: string;
    duplicateId?: string;
  }> {
    const existing = await this.findByKey(input.neoKey);
    if (existing) {
      // Hanz may have added his own copy next to neo's; say so rather than deleting his.
      const rival = await this.findAdoptable(input.summary, input.start);
      if (rival) return { event: existing, action: "duplicate", previous: rival.start, duplicateId: rival.id };
    }
    if (!existing) {
      const his = await this.findAdoptable(input.summary, input.start);
      if (his) {
        // Take over his entry instead of adding a second one beside it.
        const previous = his.start;
        return { event: await this.update(his.id, input), action: "adopted", previous };
      }
      return { event: await this.create(input), action: "created" };
    }
    const want = toBody(input);
    const cur = await this.auth.api(`${BASE}/events/${encodeURIComponent(existing.id)}`);
    const same = (a: any, b: any) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
    const startSame = same(
      cur.start?.date ?? new Date(cur.start?.dateTime).toISOString(),
      (want.start as any).date ?? (want.start as any).dateTime,
    );
    if (cur.summary === want.summary && (cur.description ?? "") === (want.description ?? "") && startSame)
      return { event: existing, action: "unchanged" };
    return { event: await this.update(existing.id, input), action: "updated" };
  }
}
