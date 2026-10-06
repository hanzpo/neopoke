// Runtime settings: one key/value table that neo can change in conversation.
// Recipes and the daemon read from here, so "remind me 48h before" or "add
// CS 240" is a settings write, not a code push. Known keys carry a type, a
// default and a description; unknown keys are allowed but flagged.
import type { DatabaseSync } from "node:sqlite";
import { openDb, retrySqliteBusy } from "../lib/db.ts";

export type SettingType = "number" | "string" | "boolean" | "string[]";

export interface SettingSpec {
  type: SettingType;
  default: unknown;
  description: string;
  min?: number;
  max?: number;
}

/** The catalogue. Add here when a new tunable appears; the manager reads this list. */
export const SETTINGS: Record<string, SettingSpec> = {
  "thread.idle_minutes": {
    type: "number",
    default: 60,
    min: 5,
    max: 1440,
    description: "Minutes of silence before a conversation resets on its own",
  },
  "workers.max_concurrent": { type: "number", default: 3, min: 1, max: 8, description: "How many background workers may run at once" },
  "notify.room": { type: "string", default: "", description: "Matrix room id where recipes post (defaults to the owner DM)" },
  "inbox.room": { type: "string", default: "", description: "Matrix room for urgent-email interrupts, the Inbox channel (defaults to notify.room)" },
  "school.room": { type: "string", default: "", description: "Matrix room for D2L deadlines, the School channel (defaults to notify.room)" },
  "d2l.courses": { type: "string[]", default: [], description: "D2L course name prefixes to monitor, e.g. ECON 371" },
  "d2l.remind_hours": {
    type: "number",
    default: 36,
    min: 1,
    max: 336,
    description: "Post a reminder when a deadline is within this many hours",
  },
  "d2l.digest_days": { type: "number", default: 7, min: 1, max: 60, description: "How far ahead the morning digest looks" },
  "email.urgent_interrupt": {
    type: "boolean",
    default: true,
    description: "Post right away when an email needs action now (else it waits for the morning brief)",
  },
  "email.lookback_hours": { type: "number", default: 24, min: 1, max: 168, description: "How far back email triage looks for new mail" },
  "calendar.remind_minutes": {
    type: "number",
    default: 30,
    min: 0,
    max: 1440,
    description: "Minutes before a timed event to post a reminder (0 disables)",
  },
  "brief.enabled": { type: "boolean", default: true, description: "Post the 8am brief (today's events, deadlines, mail needing action)" },
  "courses.sites": {
    type: "string[]",
    default: [],
    description:
      "Public course pages with deadline tables, as 'COURSE|URL', e.g. CS 240|https://student.cs.uwaterloo.ca/~cs240/f26/assignments.phtml",
  },
  "deadlines.sync_calendar": {
    type: "boolean",
    default: true,
    description: "Mirror upcoming deadlines into the main Google Calendar (with 1-day and 2-hour reminders)",
  },
  "sites.logins": {
    type: "string[]",
    default: [
      "uwaterloo|uwaterloo.ca|https://uwaterloo.ca/final-examination-schedule/saml_login?destination=%2Ffinal-examination-schedule%2F%3Fcheck_logged_in%3D1|https://uwaterloo.ca",
      "uwaterloo-learn|learn.uwaterloo.ca,outline.uwaterloo.ca|https://learn.uwaterloo.ca/d2l/login?target=%2fd2l%2fhome|https://learn.uwaterloo.ca|uwaterloo",
    ],
    description:
      "Sites neo can log into itself, as 'SITE|host1,host2|login URL|done origin|optional credential SITE'; credentials live in secrets/site-SITE.json",
  },
  "swejobs.enabled": { type: "boolean", default: true, description: "Watch company boards for new SWE/quant internships every minute" },
  "swejobs.room": { type: "string", default: "", description: "Matrix room for internship alerts (defaults to notify.room)" },
  "swejobs.allow": {
    type: "string[]",
    default: [],
    description: "Extra companies to alert on even if not in the curated list or Jev says no, e.g. Rilla",
  },
  "swejobs.block": { type: "string[]", default: [], description: "Companies never to alert on, whatever the list or Jev says" },
  "swejobs.jev_threshold": {
    type: "number",
    default: 0.85,
    min: 0,
    max: 1,
    description: "Jev P(elite or hot startup) a new company must reach to count as Shopify/Rilla/Kalshi tier",
  },
  "memory.recall_max": {
    type: "number",
    default: 5,
    min: 0,
    max: 20,
    description: "Max remembered facts injected per turn (0 disables recall)",
  },
};

export class SettingsStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = openDb(path);
    retrySqliteBusy(() =>
      this.db.exec(`
        create table if not exists settings (
          key text primary key,
          value text not null,
          updated_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
        );
      `),
    );
  }

  /** Typed read with default. */
  get<T = unknown>(key: string): T {
    const row = this.db.prepare("select value from settings where key = ?").get(key) as { value: string } | undefined;
    if (row) {
      try {
        return JSON.parse(row.value) as T;
      } catch {
        /* fall through to default */
      }
    }
    return SETTINGS[key]?.default as T;
  }

  /** Validate against the catalogue (if known) and store. Returns the stored value. */
  set(key: string, raw: unknown): unknown {
    const spec = SETTINGS[key];
    const value = spec ? coerce(key, spec, raw) : raw;
    this.db
      .prepare(
        "insert into settings (key, value, updated_at) values (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ','now')) on conflict(key) do update set value = excluded.value, updated_at = excluded.updated_at",
      )
      .run(key, JSON.stringify(value));
    return value;
  }

  /** Remove an override; the default applies again. */
  reset(key: string): boolean {
    return Number(this.db.prepare("delete from settings where key = ?").run(key).changes) > 0;
  }

  /** Every known key with its effective value, plus any unknown overrides. */
  list(): { key: string; value: unknown; default: unknown; description: string; overridden: boolean }[] {
    const rows = this.db.prepare("select key, value from settings").all() as { key: string; value: string }[];
    const over = new Map(rows.map((r) => [r.key, safeParse(r.value)]));
    const out = Object.entries(SETTINGS).map(([key, spec]) => ({
      key,
      value: over.has(key) ? over.get(key) : spec.default,
      default: spec.default,
      description: spec.description,
      overridden: over.has(key),
    }));
    for (const [key, value] of over)
      if (!SETTINGS[key]) out.push({ key, value, default: undefined, description: "(not in the catalogue)", overridden: true });
    return out;
  }

  close() {
    this.db.close();
  }
}

function safeParse(s: string): unknown {
  try {
    return JSON.parse(s);
  } catch {
    return s;
  }
}

export function coerce(key: string, spec: SettingSpec, raw: unknown): unknown {
  switch (spec.type) {
    case "number": {
      const n = typeof raw === "number" ? raw : Number(String(raw).trim());
      if (!Number.isFinite(n)) throw new Error(`${key} must be a number`);
      if (spec.min !== undefined && n < spec.min) throw new Error(`${key} must be >= ${spec.min}`);
      if (spec.max !== undefined && n > spec.max) throw new Error(`${key} must be <= ${spec.max}`);
      return n;
    }
    case "boolean": {
      if (typeof raw === "boolean") return raw;
      const s = String(raw).trim().toLowerCase();
      if (["true", "on", "yes", "1"].includes(s)) return true;
      if (["false", "off", "no", "0"].includes(s)) return false;
      throw new Error(`${key} must be true or false`);
    }
    case "string[]": {
      const arr = Array.isArray(raw) ? raw : String(raw).split(",");
      return arr.map((x) => String(x).trim()).filter(Boolean);
    }
    default:
      return String(raw);
  }
}
