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
  allDay: boolean;
  location: string;
  description: string;
  link: string;
  neoKey: string | null;
}

const isDate = (s: string) => /^\d{4}-\d{2}-\d{2}$/.test(s);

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
  return new Date(t.dateTime!).toLocaleString("en-CA", { timeZone: TZ, weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

export function toOut(e: any): EventOut {
  return {
    id: e.id,
    summary: e.summary ?? "(no title)",
    start: fmtTime(e.start),
    end: fmtTime(e.end),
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
  if (input.reminderMinutes) body.reminders = { useDefault: false, overrides: input.reminderMinutes.map((m) => ({ method: "popup", minutes: m })) };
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
    const params = new URLSearchParams({ timeMin: new Date(timeMin).toISOString(), timeMax: new Date(timeMax).toISOString(), singleEvents: "true", orderBy: "startTime", maxResults: String(Math.min(250, max)) });
    if (q) params.set("q", q);
    const r = await this.auth.api(`${BASE}/events?${params}`);
    return (r.items ?? []).map(toOut);
  }

  async get(id: string): Promise<EventOut> {
    return toOut(await this.auth.api(`${BASE}/events/${encodeURIComponent(id)}`));
  }

  async create(input: EventInput): Promise<EventOut> {
    return toOut(await this.auth.api(`${BASE}/events`, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(toBody(input)) }));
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
    if (patch.reminderMinutes) body.reminders = { useDefault: false, overrides: patch.reminderMinutes.map((m) => ({ method: "popup", minutes: m })) };
    return toOut(await this.auth.api(`${BASE}/events/${encodeURIComponent(id)}`, { method: "PATCH", headers: { "content-type": "application/json" }, body: JSON.stringify(body) }));
  }

  async remove(id: string): Promise<void> {
    const token = await this.auth.token();
    const res = await fetch(`${BASE}/events/${encodeURIComponent(id)}`, { method: "DELETE", headers: { authorization: `Bearer ${token}` } });
    if (!res.ok && res.status !== 410) throw new Error(`calendar delete ${res.status}`);
  }

  /** Find the event neo created under this key, if any (used by recipes for idempotent sync). */
  async findByKey(neoKey: string): Promise<EventOut | null> {
    const params = new URLSearchParams({ privateExtendedProperty: `neoKey=${neoKey}`, singleEvents: "true", maxResults: "2", showDeleted: "false" });
    const r = await this.auth.api(`${BASE}/events?${params}`);
    const e = (r.items ?? [])[0];
    return e ? toOut(e) : null;
  }

  /** Create or update by key. Returns the event and whether it changed. */
  async upsert(input: EventInput & { neoKey: string }): Promise<{ event: EventOut; action: "created" | "updated" | "unchanged" }> {
    const existing = await this.findByKey(input.neoKey);
    if (!existing) return { event: await this.create(input), action: "created" };
    const want = toBody(input);
    const cur = await this.auth.api(`${BASE}/events/${encodeURIComponent(existing.id)}`);
    const same = (a: any, b: any) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
    const startSame = same(cur.start?.date ?? new Date(cur.start?.dateTime).toISOString(), (want.start as any).date ?? (want.start as any).dateTime);
    if (cur.summary === want.summary && (cur.description ?? "") === (want.description ?? "") && startSame) return { event: existing, action: "unchanged" };
    return { event: await this.update(existing.id, input), action: "updated" };
  }
}
