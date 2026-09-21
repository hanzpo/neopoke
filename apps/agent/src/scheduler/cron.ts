const RANGES = [
  [0, 59],
  [0, 23],
  [1, 31],
  [1, 12],
  [0, 6],
] as const;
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
  oct: 10,
  nov: 11,
  dec: 12,
};
const DAYS: Record<string, number> = { sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6 };

export interface CronSpec {
  fields: Set<number>[];
  dayAny: boolean;
  weekdayAny: boolean;
}

export function validateTimezone(zone: string): void {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: zone }).format();
  } catch {
    throw new Error(`invalid timezone: ${zone}`);
  }
}

export function parseCron(expression: string): CronSpec {
  const parts = expression.trim().toLowerCase().split(/\s+/);
  if (parts.length !== 5) throw new Error("cron must have 5 fields: minute hour day month weekday");
  const fields = parts.map((part, i) => {
    const range = RANGES[i]!;
    return parseField(part!, range[0], range[1], i === 3 ? MONTHS : i === 4 ? DAYS : undefined, i === 4);
  });
  return { fields, dayAny: parts[2] === "*", weekdayAny: parts[4] === "*" };
}

function parseField(input: string, min: number, max: number, names?: Record<string, number>, weekday = false): Set<number> {
  const out = new Set<number>();
  const value = (raw: string): number => {
    const n = names?.[raw] ?? Number(raw);
    const normalized = weekday && n === 7 ? 0 : n;
    if (!Number.isInteger(normalized) || normalized < min || normalized > max) throw new Error(`invalid cron field: ${input}`);
    return normalized;
  };
  for (const item of input.split(",")) {
    const [base, stepRaw] = item.split("/");
    const step = stepRaw === undefined ? 1 : Number(stepRaw);
    if (!Number.isInteger(step) || step < 1) throw new Error(`invalid cron step: ${item}`);
    let lo: number, hi: number;
    if (base === "*") [lo, hi] = [min, max];
    else if (base!.includes("-")) {
      const pair = base!.split("-");
      if (pair.length !== 2) throw new Error(`invalid cron range: ${item}`);
      lo = value(pair[0]!);
      hi = value(pair[1]!);
      if (lo > hi) throw new Error(`invalid cron range: ${item}`);
    } else lo = hi = value(base!);
    for (let n = lo; n <= hi; n += step) out.add(weekday && n === 7 ? 0 : n);
  }
  return out;
}

export function cronMatches(spec: CronSpec, date: Date, timezone: string): boolean {
  const p = new Intl.DateTimeFormat("en-US", {
    timeZone: timezone,
    minute: "numeric",
    hour: "numeric",
    day: "numeric",
    month: "numeric",
    weekday: "short",
    hourCycle: "h23",
  }).formatToParts(date);
  const get = (type: Intl.DateTimeFormatPartTypes) => p.find((x) => x.type === type)!.value;
  const vals = [Number(get("minute")), Number(get("hour")), Number(get("day")), Number(get("month")), DAYS[get("weekday").toLowerCase()]!];
  const basic = spec.fields[0]!.has(vals[0]!) && spec.fields[1]!.has(vals[1]!) && spec.fields[3]!.has(vals[3]!);
  const dom = spec.fields[2]!.has(vals[2]!);
  const dow = spec.fields[4]!.has(vals[4]!);
  const dayMatch = spec.dayAny ? dow : spec.weekdayAny ? dom : dom || dow; // cron's traditional OR semantics
  return basic && dayMatch;
}
