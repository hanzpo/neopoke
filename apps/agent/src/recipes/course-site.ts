// Deadlines from a public course web page (e.g. CS 240's assignments table).
// Deterministic: finds tables whose header has a "due" column, reads one deadline per row.
import { zonedTimeToIso } from "../google/calendar.ts";

export interface SiteDeadline {
  title: string;
  due: string; // ISO
}

const MONTHS: Record<string, number> = {
  jan: 1,
  feb: 2,
  mar: 3,
  apr: 4,
  may: 5,
  jun: 6,
  jul: 7,
  aug: 8,
  sep: 9,
  sept: 9,
  oct: 10,
  nov: 11,
  dec: 12,
};

/** "Tuesday, September 22, 2026 at 5pm" | "Sep 22, 2026 11:59 PM" | "2026-09-22 17:00" | "Oct 6" (year inferred). Null for TBA/unparseable. */
export function parseDueDate(text: string, now = new Date()): string | null {
  const t = text.replace(/\s+/g, " ").trim();
  if (!t || /\btba\b|\btbd\b|\$\(/i.test(t)) return null;
  let y: number | undefined, m: number | undefined, d: number | undefined;
  let iso = t.match(/(\d{4})-(\d{2})-(\d{2})/);
  if (iso) [y, m, d] = [Number(iso[1]), Number(iso[2]), Number(iso[3])];
  else {
    const md = t.match(/\b(jan|feb|mar|apr|may|jun|jul|aug|sept?|oct|nov|dec)[a-z]*\.?\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?/i);
    const dm = t.match(/\b(\d{1,2})(?:st|nd|rd|th)?\s+(jan|feb|mar|apr|may|jun|jul|aug|sept?|oct|nov|dec)[a-z]*\.?(?:,?\s+(\d{4}))?/i);
    if (md) [m, d, y] = [MONTHS[md[1].toLowerCase()], Number(md[2]), md[3] ? Number(md[3]) : undefined];
    else if (dm) [d, m, y] = [Number(dm[1]), MONTHS[dm[2].toLowerCase()], dm[3] ? Number(dm[3]) : undefined];
    else return null;
    if (y === undefined) {
      // no year: the nearest occurrence that is not more than ~2 months in the past
      const cy = now.getFullYear();
      const cand = new Date(Date.UTC(cy, m - 1, d));
      y = cand.getTime() < now.getTime() - 60 * 86400_000 ? cy + 1 : cy;
    }
  }
  if (!m || !d || !y || m < 1 || m > 12 || d < 1 || d > 31) return null;
  // time: "5pm", "5:00 pm", "17:00", "11:59PM"; default end of day
  let h = 23,
    mi = 59;
  const tm = t.match(/\b(\d{1,2})(?::(\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)\b/i) ?? t.match(/\b(\d{1,2}):(\d{2})\b(?!\s*(?:am|pm))/i);
  if (tm) {
    h = Number(tm[1]);
    mi = tm[2] ? Number(tm[2]) : 0;
    const ap = (tm[3] ?? "").toLowerCase().replace(/\./g, "");
    if (ap === "pm" && h < 12) h += 12;
    if (ap === "am" && h === 12) h = 0;
  }
  if (h > 23 || mi > 59) return null;
  return zonedTimeToIso(y, m, d, h, mi);
}

const strip = (html: string) =>
  html
    .replace(/<!--[\s\S]*?-->/g, "")
    .replace(/<[^>]+>/g, " ")
    .replace(/&nbsp;/g, " ")
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&#39;/g, "'")
    .replace(/&quot;/g, '"')
    .replace(/\s+/g, " ")
    .trim();

/** Cells of one <tr>; tolerates unclosed <td>/<tr> (common on hand-written course pages). */
function cells(row: string): string[] {
  return [...row.matchAll(/<t([hd])[^>]*>([\s\S]*?)(?=<t[hd][^>]*>|<\/tr>|$)/gi)].map((m) => strip(m[2]));
}

/** Drop HTML comments and struck-out text (rescheduled dates are often left in as <s>old</s> new). */
const clean = (html: string) => html.replace(/<!--[\s\S]*?-->/g, "").replace(/<(s|del|strike)\b[^>]*>[\s\S]*?<\/\1>/gi, "");

export function parseCourseTables(html: string, now = new Date()): SiteDeadline[] {
  const out: SiteDeadline[] = [];
  const seen = new Set<string>();
  for (const table of clean(html).match(/<table[\s\S]*?<\/table>/gi) ?? []) {
    const rows = table.split(/<tr[^>]*>/i).slice(1);
    if (rows.length < 2) continue;
    const header = cells(rows[0]).map((c) => c.toLowerCase());
    let dueCol = header.findIndex((c) => /\bdue\b|deadline/.test(c));
    if (dueCol < 0) continue;
    const titleCol = Math.max(
      0,
      header.findIndex((c) => /assignment|what|item|name|title|task|assessment/.test(c)),
    );
    for (const r of rows.slice(1)) {
      const c = cells(r);
      if (c.length <= dueCol) continue;
      const title = c[titleCol];
      let due = parseDueDate(c[dueCol], now);
      // Exams: the "due" column holds the end time; the start is what matters. Take the earliest time in the row.
      if (due && /\b(exam|midterm|final|test)\b/i.test(title)) {
        const times = c
          .filter((_, i) => i !== titleCol)
          .map((x) => parseDueDate(x, now))
          .filter((x): x is string => Boolean(x));
        if (times.length) due = times.sort()[0];
      }
      if (!title || !due) continue;
      const key = title.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      out.push({ title, due });
    }
  }
  return out;
}

/** List/paragraph items like "Assignment 1 (due September 25th at 5:00pm)" or "A2 — due Oct 2, 11:59pm". */
export function parseDueLines(html: string, now = new Date()): SiteDeadline[] {
  const out: SiteDeadline[] = [];
  const seen = new Set<string>();
  for (const m of clean(html).matchAll(/<(li|p|h[2-6]|dt|dd)\b[^>]*>([\s\S]*?)<\/\1>/gi)) {
    const text = strip(m[2]);
    const hit = text.match(/^(.{2,80}?)\s*[(\[\-–—:,]*\s*\bdue\b\s*:?\s*(?:on\s+|by\s+)?(.+?)[)\]]?\s*\.?$/i);
    if (!hit) continue;
    const title = hit[1].replace(/[\s:\-–—]+$/, "").trim();
    const due = parseDueDate(hit[2], now);
    if (!title || !due || seen.has(title.toLowerCase())) continue;
    seen.add(title.toLowerCase());
    out.push({ title, due });
  }
  return out;
}

/** Everything the page says is due: table rows first, then list/paragraph items not already covered. */
export function parseCoursePage(html: string, now = new Date()): SiteDeadline[] {
  const items = parseCourseTables(html, now);
  const have = new Set(items.map((i) => i.title.toLowerCase()));
  for (const it of parseDueLines(html, now)) if (!have.has(it.title.toLowerCase())) items.push(it);
  return items;
}

/** Stable key for a title: "Assignment 1" -> "assignment-1", "Programming Question 1 (PQ1)" -> "programming-question-1-pq1". */
export const slug = (s: string) =>
  s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 60);
