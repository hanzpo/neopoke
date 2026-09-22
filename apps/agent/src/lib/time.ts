/** Everything Hanz sees is in his timezone; nothing in this system is UTC-facing. */
export const TZ = "America/Toronto";

/** "Tue, Sep 29, 11:59 PM" — the one format for a deadline or an event. */
export function fmtDateTime(iso: string | Date): string {
  return new Date(iso).toLocaleString("en-US", {
    timeZone: TZ,
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
}

/** "11:59 PM" — for things already known to be today. */
export function fmtClock(iso: string | Date): string {
  return new Date(iso).toLocaleString("en-US", { timeZone: TZ, hour: "numeric", minute: "2-digit" });
}

function tzParts(d: Date, tz = TZ) {
  const parts = new Intl.DateTimeFormat("en-CA", {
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
    .map((x) => [x.type, Number(x.value)]);
  return Object.fromEntries(parts) as { year: number; month: number; day: number; hour: number; minute: number; second: number };
}

/** Wall-clock time in a zone -> the UTC instant (DST-aware away from the transition hour). */
export function zonedTimeToIso(y: number, m: number, d: number, h = 0, mi = 0, tz = TZ): string {
  const guess = Date.UTC(y, m - 1, d, h, mi);
  const p = tzParts(new Date(guess), tz);
  const offset = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - guess;
  return new Date(guess - offset).toISOString();
}

/** Local midnight in the zone for a YYYY-MM-DD, or for the day containing an instant. */
export function startOfDayTz(dayOrInstant: string | Date, tz = TZ): Date {
  let y: number, m: number, d: number;
  if (typeof dayOrInstant === "string" && /^\d{4}-\d{2}-\d{2}$/.test(dayOrInstant)) {
    [y, m, d] = dayOrInstant.split("-").map(Number) as [number, number, number];
  } else {
    const p = tzParts(typeof dayOrInstant === "string" ? new Date(dayOrInstant) : dayOrInstant, tz);
    [y, m, d] = [p.year, p.month, p.day];
  }
  return new Date(zonedTimeToIso(y, m, d, 0, 0, tz));
}
