const DAYS = ["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"];
const MONTHS = ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"];
const MONTH_NAMES = ["january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"];
const DAY_WORDS: Record<string, number> = { mon: 1, tue: 2, tues: 2, wed: 3, thu: 4, thur: 4, thurs: 4, fri: 5 };

export const iso = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;

const addDays = (d: Date, n: number) => new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);

/** Next Monday, for "next week". */
export const nextWeek = (now = new Date()) => addDays(now, ((8 - now.getDay()) % 7) || 7);

function dayFor(word: string, now: Date): Date | null {
  const w = word.toLowerCase().replace(/\.$/, "");
  if (w === "today" || w === "tod") return addDays(now, 0);
  if (w === "tomorrow" || w === "tmr" || w === "tmrw") return addDays(now, 1);
  const di = DAYS.includes(w) ? DAYS.indexOf(w) : (DAY_WORDS[w] ?? -1);
  if (di >= 0) return addDays(now, ((di - now.getDay() + 7) % 7) || 7);
  return null;
}

function monthDay(m: string, d: string, now: Date): Date | null {
  const w = m.toLowerCase();
  const mi = MONTHS.includes(w) ? MONTHS.indexOf(w) : w === "sept" ? 8 : MONTH_NAMES.indexOf(w);
  const day = Number(d);
  if (mi < 0 || !day || day > 31) return null;
  let out = new Date(now.getFullYear(), mi, day);
  if (out < addDays(now, -1)) out = new Date(now.getFullYear() + 1, mi, day);
  return out;
}

/** A due date typed at the end of a to-do ("call sam tomorrow", "essay fri", "nov 20",
 *  "in 3 days", "next week"): the text without it and the date, or the text as it was. */
export function parseDue(input: string, now = new Date()): { text: string; due: string | null } {
  const s = input.trim();
  const rules: [RegExp, (m: RegExpExecArray) => Date | null][] = [
    [/\s+(?:by\s+|on\s+|due\s+)?next week$/i, () => nextWeek(now)],
    [/\s+in (\d{1,2}) days?$/i, (m) => addDays(now, Number(m[1]))],
    [/\s+(?:by\s+|on\s+|due\s+)?([a-z]{3,9})\.? (\d{1,2})$/i, (m) => monthDay(m[1]!, m[2]!, now)],
    [/\s+(?:by\s+|on\s+|due\s+)?(\d{1,2}) ([a-z]{3,9})\.?$/i, (m) => monthDay(m[2]!, m[1]!, now)],
    [/\s+(?:by\s+|on\s+|due\s+)?(\d{1,2})\/(\d{1,2})$/, (m) => monthDay(MONTHS[Number(m[1]) - 1] ?? "", m[2]!, now)],
    [/\s+(?:by\s+|on\s+|due\s+)?([a-z]+)$/i, (m) => dayFor(m[1]!, now)],
  ];
  for (const [re, f] of rules) {
    const m = re.exec(s);
    if (!m) continue;
    const d = f(m);
    if (d) return { text: s.slice(0, m.index).trim(), due: iso(d) };
  }
  return { text: s, due: null };
}

/** "Today", "Tomorrow", "Yesterday", a weekday this week, else "Nov 12". */
export function shortDate(day: string, now = new Date()) {
  const d = new Date(`${day.slice(0, 10)}T12:00:00`);
  const days = Math.round((d.getTime() - new Date(now.getFullYear(), now.getMonth(), now.getDate(), 12).getTime()) / 86400_000);
  if (days === 0) return "Today";
  if (days === 1) return "Tomorrow";
  if (days === -1) return "Yesterday";
  if (days > 1 && days < 7) return d.toLocaleDateString([], { weekday: "short" });
  return d.toLocaleDateString([], { month: "short", day: "numeric" });
}

type When = string | number | Date;

/** "3:04 PM" */
export const shortTime = (when: When) => new Date(when).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

/** "Nov 11, 3:04 PM" */
export const shortDateTime = (when: When) => new Date(when).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
