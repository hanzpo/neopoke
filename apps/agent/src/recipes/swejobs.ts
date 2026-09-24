// Recipe: catch new SWE/quant internship postings at top companies within a minute or two
// of going live, and post each one to Matrix.
//
// Runs every minute as a scheduler script job (deploy/scripts/swejobs wraps it).
// Polls ~200 company boards directly (Greenhouse, Lever, Ashby, Workday, ...) listed in
// swejobs-companies.json, plus the Simplify and NUFT community lists for companies whose
// own career sites cannot be polled (Google, Meta, Citadel, ...). Every request is an
// ETag conditional GET, so a quiet minute costs almost nothing.
//
// Only companies at the bar get through: the curated list, plus `swejobs.allow`. A company
// seen for the first time on a community list is scored once by Jev against the bar and
// cached; `swejobs.block` overrides everything. A board or list seen for the first time is
// recorded silently, so adding a company never floods the room with its backlog.
//
//   swejobs            # poll, post new postings
//   swejobs --dry-run  # print what would be posted, change nothing
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { SettingsStore } from "../settings/store.ts";
import { DecisionLog, JevClient } from "../../../../packages/jev/src/index.ts";
import { DB_PATH, NEO, openStateDb, postMatrix } from "./shared.ts";
import {
  type Board,
  type Posting,
  type Request,
  NUFT_URL,
  SIMPLIFY_URL,
  META_BROWSER_UA,
  META_GRAPHQL,
  META_PAGE,
  ago,
  backoffMinutes,
  boardId,
  boardRequests,
  canonicalKey,
  identity,
  metaDocId,
  metaLsd,
  metaScripts,
  metaSearchBody,
  normCompany,
  parseBoard,
  parseNuft,
  parseSimplify,
} from "./swejobs-sources.ts";

const DRY = process.argv.includes("--dry-run");
const ACTOR = "recipe:swejobs";
const CONCURRENCY = 16;
const TIMEOUT_MS = 8000;
// Some career sites (Citadel, Google) turn away anything that does not look like a browser.
const UA = "Mozilla/5.0 (compatible; neopoke-swejobs; +https://github.com/hanzpo)";
/** Jev calls per run; the rest wait a minute rather than stall this one. */
const JEV_PER_RUN = 15;
/** A source failing for this long is reported once. Measured in time, not runs, since a
 *  rate-limited source backs off and is tried less often. */
const FAIL_ALERT_MINUTES = 60;
/** Same company + title within this window is one job (other locations, other lists).
 *  Past it, a reopened "Software Engineering Intern" is a new cycle and news again. */
const IDENT_WINDOW_DAYS = 21;

const LISTS = new Set(["simplify", "nuft"]);

interface Catalogue {
  /** Companies at the bar that have no pollable board (covered by the community lists). */
  top: string[];
  /** alternate name -> canonical name, so "HRT" and "Hudson River Trading" are one company */
  aliases: Record<string, string>;
  boards: Board[];
}

// ---- env / io -------------------------------------------------------------------

/** Recipes are their own processes, so they read ~/.neopoke/.env themselves. */
function loadEnv() {
  const f = join(NEO, ".env");
  if (!existsSync(f)) return;
  for (const line of readFileSync(f, "utf8").split("\n")) {
    const m = line.match(/^\s*(?:export\s+)?([A-Z0-9_]+)\s*=\s*(.*)\s*$/);
    if (m && !process.env[m[1]]) process.env[m[1]] = m[2].replace(/^["']|["']$/g, "");
  }
}

function loadCatalogue(): Catalogue {
  return JSON.parse(readFileSync(new URL("./swejobs-companies.json", import.meta.url), "utf8"));
}

interface Fetched {
  status: number;
  body: string | null;
  etag: string | null;
}

async function get(url: string, etag: string | null, method = "GET", body?: string, extra: Record<string, string> = {}): Promise<Fetched> {
  const headers: Record<string, string> = { "user-agent": UA, accept: "application/json, text/html, application/xml, */*" };
  if (etag) headers["if-none-match"] = etag;
  if (body) headers["content-type"] = "application/json";
  Object.assign(headers, extra);
  const res = await fetch(url, { method, headers, body, signal: AbortSignal.timeout(TIMEOUT_MS) });
  if (res.status === 304) return { status: 304, body: null, etag };
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return { status: res.status, body: await res.text(), etag: res.headers.get("etag") };
}

/** Meta: page (for the LSD token) then GraphQL. `docId` is the cached query id; a
 *  failure with it triggers one rediscovery from the page's JS bundles. Returns the
 *  response text and the doc_id that worked, which is cached in the etag column. */
async function fetchMeta(docId: string | null): Promise<{ text: string; docId: string }> {
  const browser = {
    "user-agent": META_BROWSER_UA,
    "accept-language": "en-US,en;q=0.9",
  };
  const page = await get(META_PAGE, null, "GET", undefined, {
    ...browser,
    accept: "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
    "sec-fetch-mode": "navigate",
    "sec-fetch-dest": "document",
    "sec-fetch-site": "none",
  });
  const html = page.body ?? "";
  const lsd = metaLsd(html);
  if (!lsd) throw new Error("meta: no LSD token on the search page");
  const search = (id: string) =>
    get(META_GRAPHQL, null, "POST", metaSearchBody(lsd, id), {
      ...browser,
      accept: "*/*",
      "content-type": "application/x-www-form-urlencoded",
      "x-fb-lsd": lsd,
      origin: "https://www.metacareers.com",
      referer: META_PAGE,
      "sec-fetch-site": "same-origin",
      "sec-fetch-mode": "cors",
      "sec-fetch-dest": "empty",
    }).then((r) => {
      const text = r.body ?? "";
      if (!JSON.parse(text.split("\n")[0]).data?.job_search_with_featured_jobs) throw new Error("meta: unexpected response");
      return text;
    });
  if (docId) {
    try {
      return { text: await search(docId), docId };
    } catch {
      /* stale doc_id: rediscover below */
    }
  }
  for (const src of metaScripts(html)) {
    const js = await get(src, null, "GET", undefined, browser).catch(() => null);
    const found = js?.body ? metaDocId(js.body) : null;
    if (found) return { text: await search(found), docId: found };
  }
  throw new Error("meta: query doc_id not found in the page's scripts");
}

async function pool<T>(items: T[], n: number, fn: (t: T) => Promise<void>) {
  let i = 0;
  await Promise.all(
    Array.from({ length: Math.min(n, items.length) }, async () => {
      while (i < items.length) await fn(items[i++]);
    }),
  );
}

// ---- state ----------------------------------------------------------------------

class State {
  db;
  settings: SettingsStore;
  constructor() {
    this.db = openStateDb();
    this.settings = new SettingsStore(DB_PATH);
    this.db.exec(`
      create table if not exists swejobs_sources (
        source text primary key, etag text, seeded_at text, fails integer not null default 0,
        last_error text, alerted integer not null default 0, last_ok text,
        next_at text, first_failed_at text  -- next_at: not before (interval or 429 backoff)
      );
      create table if not exists swejobs_postings (
        key text primary key, ident text not null, company text not null, title text not null,
        location text, url text not null, source text not null, posted_at text,
        first_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        status text not null  -- seeded | notified | duplicate | below_bar | blocked
      );
      create index if not exists swejobs_postings_ident on swejobs_postings(ident);
      create table if not exists swejobs_companies (
        norm text primary key, name text not null, verdict integer not null, p real,
        decided_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
      );
    `);
    const cols = (this.db.prepare("pragma table_info(swejobs_sources)").all() as { name: string }[]).map((c) => c.name);
    for (const c of ["next_at", "first_failed_at"]) if (!cols.includes(c)) this.db.exec(`alter table swejobs_sources add column ${c} text`);
    if (DRY) this.db.exec("begin");
  }
  done() {
    if (DRY) this.db.exec("rollback");
    this.settings.close();
    this.db.close();
  }
  room(): string {
    const r = this.settings.get<string>("swejobs.room") || this.settings.get<string>("notify.room");
    if (!r) throw new Error("set swejobs.room or notify.room");
    return r;
  }
  source(name: string) {
    return this.db.prepare("select * from swejobs_sources where source = ?").get(name) as
      | { etag: string | null; seeded_at: string | null; fails: number; alerted: number; next_at: string | null }
      | undefined;
  }
  sourceOk(name: string, etag: string | null, nextAt: string | null) {
    this.db
      .prepare(
        `insert into swejobs_sources (source, etag, seeded_at, fails, last_ok, next_at) values (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ','now'), 0, strftime('%Y-%m-%dT%H:%M:%fZ','now'), ?)
         on conflict(source) do update set etag = coalesce(excluded.etag, etag), fails = 0, alerted = 0, last_error = null,
           last_ok = excluded.last_ok, next_at = excluded.next_at, first_failed_at = null`,
      )
      .run(name, etag, nextAt);
  }
  /** Records a failure; a 429 also pushes the next attempt out. Returns the new state. */
  sourceFailed(name: string, error: string, now: Date): { fails: number; alerted: number; first_failed_at: string } {
    const nowIso = now.toISOString();
    this.db
      .prepare(
        `insert into swejobs_sources (source, fails, last_error, first_failed_at) values (?, 1, ?, ?)
         on conflict(source) do update set fails = fails + 1, last_error = excluded.last_error,
           first_failed_at = coalesce(first_failed_at, excluded.first_failed_at)`,
      )
      .run(name, error, nowIso);
    const row = this.db.prepare("select fails, alerted, first_failed_at from swejobs_sources where source = ?").get(name) as any;
    const next = error.includes("HTTP 429") ? new Date(now.getTime() + backoffMinutes(row.fails) * 60_000).toISOString() : null;
    this.db.prepare("update swejobs_sources set next_at = ? where source = ?").run(next, name);
    return row;
  }
}

// ---- company bar ----------------------------------------------------------------

// A bucket choice separates better than a yes/no "at the bar?": asked directly, Jev
// rated Oracle and Cisco above Rilla and Glean. As buckets, legacy and non-tech firms
// land near 0 and hot startups near 1, so the bar is P(elite) + P(hot_startup).
const BAR_QUESTION = {
  tier: {
    type: "choice" as const,
    instructions: "Which bucket fits this company as an employer of software engineering interns?",
    criteria: {
      elite: "FAANG-class big tech, top quant/trading firm, or top AI lab",
      hot_startup: "well-known, high-growth, venture-backed tech startup or scale-up (e.g. Ramp, Rilla, Kalshi, Notion, Glean, Hebbia, Whatnot)",
      legacy_enterprise: "large established non-elite tech company (e.g. Oracle, Cisco, IBM, Intel, Texas Instruments)",
      non_tech: "bank, insurer, retailer, manufacturer, government, consultancy or other non-tech business",
      unknown_small: "small, obscure or unrecognised company",
    },
  },
};

class Bar {
  private top = new Map<string, string>(); // norm -> display name
  private allow: Set<string>;
  private block: Set<string>;
  private aliases = new Map<string, string>();
  private jev = new JevClient();
  private log = new DecisionLog(join(NEO, "decisions.jsonl"));
  jevCalls = 0;
  private st: State;
  constructor(st: State, cat: Catalogue) {
    this.st = st;
    for (const [alt, canon] of Object.entries(cat.aliases)) this.aliases.set(normCompany(alt), canon);
    for (const n of [...cat.top, ...cat.boards.map((b) => b.name)]) this.top.set(normCompany(n), n);
    this.allow = new Set(st.settings.get<string[]>("swejobs.allow").map(normCompany));
    this.block = new Set(st.settings.get<string[]>("swejobs.block").map(normCompany));
  }
  /** The name we show and key on: aliases folded into one company. */
  canonical(company: string): string {
    return this.aliases.get(normCompany(company)) ?? this.top.get(normCompany(company)) ?? company;
  }
  /** "yes" | "no" | "blocked" | "later" (Jev budget spent this run). `note` explains a Jev yes. */
  async judge(company: string, titles: string[]): Promise<{ verdict: "yes" | "no" | "blocked" | "later"; note?: string }> {
    const n = normCompany(company);
    if (this.block.has(n)) return { verdict: "blocked" };
    if (this.top.has(n) || this.allow.has(n)) return { verdict: "yes" };
    const cached = this.st.db.prepare("select verdict from swejobs_companies where norm = ?").get(n) as { verdict: number } | undefined;
    if (cached) return { verdict: cached.verdict ? "yes" : "no" };
    if (!this.jev.configured) return { verdict: "no" };
    if (this.jevCalls >= JEV_PER_RUN) return { verdict: "later" };
    this.jevCalls++;
    const state = { company, example_titles: titles.slice(0, 5) };
    try {
      const r = await this.jev.evaluate(state, BAR_QUESTION);
      this.log.record("swejobs.company", state, BAR_QUESTION, r);
      const probs = r.answers.tier.probabilities;
      const p = probs.elite + probs.hot_startup;
      const yes = p >= this.st.settings.get<number>("swejobs.jev_threshold");
      this.st.db
        .prepare("insert or replace into swejobs_companies (norm, name, verdict, p) values (?, ?, ?, ?)")
        .run(n, company, yes ? 1 : 0, p);
      console.log(`bar: ${company} p=${p.toFixed(2)} -> ${yes ? "yes" : "no"}`);
      return yes ? { verdict: "yes", note: `new company, Jev ${p.toFixed(2)}` } : { verdict: "no" };
    } catch (e) {
      console.error(`bar: jev failed for ${company}: ${(e as Error).message}`);
      return { verdict: "later" };
    }
  }
}

// ---- run ------------------------------------------------------------------------

interface SourceResult {
  name: string;
  postings: Posting[];
  seeding: boolean;
}

async function collect(st: State, cat: Catalogue): Promise<{ results: SourceResult[]; failed: string[] }> {
  const results: SourceResult[] = [];
  const failed: string[] = [];
  const now = new Date();
  const specs: {
    name: string;
    reqs: Request[];
    parse: (text: string) => Posting[];
    custom?: (cached: string | null) => Promise<{ text: string; cache: string }>;
    every?: number;
  }[] = [
    { name: "simplify", reqs: [{ method: "GET", url: SIMPLIFY_URL }], parse: parseSimplify },
    { name: "nuft", reqs: [{ method: "GET", url: NUFT_URL }], parse: parseNuft },
    ...cat.boards.map((b) => ({
      name: boardId(b),
      reqs: b.ats === "meta" ? [] : boardRequests(b),
      parse: (t: string) => parseBoard(b, t, now),
      custom: b.ats === "meta" ? (c: string | null) => fetchMeta(c).then((r) => ({ text: r.text, cache: r.docId })) : undefined,
      every: b.every,
    })),
  ];
  await pool(specs, CONCURRENCY, async (s) => {
    const prev = st.source(s.name);
    if (prev?.next_at && new Date(prev.next_at) > now) return; // interval or backoff: not this run
    try {
      // A single GET is conditional on its ETag; paged or POST boards are fetched in full.
      const conditional = s.reqs.length === 1 && s.reqs[0].method === "GET";
      const postings: Posting[] = [];
      let etag: string | null = null;
      if (s.custom) {
        // Custom fetchers keep their own cache (Meta: the query doc_id) in the etag column.
        const r = await s.custom(prev?.etag ?? null);
        postings.push(...s.parse(r.text));
        etag = r.cache;
      }
      for (const req of s.reqs) {
        const r = await get(req.url, conditional ? (prev?.etag ?? null) : null, req.method, req.body);
        if (r.body !== null) postings.push(...s.parse(r.body));
        if (conditional) etag = r.etag;
      }
      results.push({ name: s.name, postings, seeding: !prev?.seeded_at });
      if (!DRY) st.sourceOk(s.name, etag, s.every ? new Date(now.getTime() + (s.every * 60 - 30) * 1000).toISOString() : null);
    } catch (e) {
      const msg = (e as Error).message;
      failed.push(s.name);
      if (DRY) return console.log(`${s.name}: ${msg}`);
      const f = st.sourceFailed(s.name, msg, now);
      if (!f.alerted && now.getTime() - new Date(f.first_failed_at).getTime() >= FAIL_ALERT_MINUTES * 60_000) {
        st.db.prepare("update swejobs_sources set alerted = 1 where source = ?").run(s.name);
        await postMatrix(
          st.room(),
          `swejobs: ${s.name} has failed for an hour (${msg}). Its postings are not being watched until it recovers.`,
          { actor: ACTOR },
        );
      }
    }
  });
  return { results, failed };
}

async function run(st: State) {
  if (!st.settings.get<boolean>("swejobs.enabled")) return console.log("swejobs: disabled");
  const cat = loadCatalogue();
  const bar = new Bar(st, cat);
  const now = new Date();
  const { results, failed } = await collect(st, cat);

  const known = st.db.prepare("select 1 from swejobs_postings where key = ?");
  const knownIdent = st.db.prepare("select 1 from swejobs_postings where ident = ? and first_seen > ? limit 1");
  const identCutoff = new Date(now.getTime() - IDENT_WINDOW_DAYS * 86400_000).toISOString();
  const insert = st.db.prepare(
    "insert or ignore into swejobs_postings (key, ident, company, title, location, url, source, posted_at, status) values (?,?,?,?,?,?,?,?,?)",
  );
  const record = (key: string, p: Posting, status: string) =>
    insert.run(key, identity(p), p.company, p.title, p.location, p.url, p.source, p.postedAt, status);

  // Direct boards first: when a list and a board both have the job, the board's link and
  // publish time win.
  results.sort((a, b) => Number(LISTS.has(a.name)) - Number(LISTS.has(b.name)));
  const fresh: { key: string; p: Posting }[] = [];
  const seenThisRun = new Set<string>();
  let seeded = 0;
  for (const r of results) {
    for (const raw of r.postings) {
      const p = { ...raw, company: bar.canonical(raw.company) };
      const key = canonicalKey(p.url);
      const ident = identity(p);
      if (known.get(key)) continue;
      if (seenThisRun.has(ident) || knownIdent.get(ident, identCutoff)) {
        record(key, p, "duplicate");
        continue;
      }
      seenThisRun.add(ident);
      if (r.seeding) {
        record(key, p, "seeded");
        seeded++;
        continue;
      }
      fresh.push({ key, p });
    }
  }

  const titlesBy = new Map<string, string[]>();
  for (const { p } of fresh) titlesBy.set(p.company, [...(titlesBy.get(p.company) ?? []), p.title]);
  const verdicts = new Map<string, Awaited<ReturnType<Bar["judge"]>>>();
  for (const [company, titles] of titlesBy) verdicts.set(company, await bar.judge(company, titles));

  const hits: { p: Posting; note?: string }[] = [];
  for (const { key, p } of fresh) {
    const v = verdicts.get(p.company)!;
    if (v.verdict === "later") continue; // not recorded: judged on a later run
    if (v.verdict === "yes") hits.push({ p, note: v.note });
    record(key, p, v.verdict === "yes" ? "notified" : v.verdict === "no" ? "below_bar" : "blocked");
  }

  if (hits.length) {
    const lines = hits.map(({ p, note }) => {
      const meta = [p.location, ago(p.postedAt, now), LISTS.has(p.source) ? `via ${p.source}` : "", note]
        .filter(Boolean)
        .join(" · ");
      return `🚨 **${p.company}** — ${p.title}\n${meta}\n${p.url}`;
    });
    // One message per posting would bury the room during a big drop; one per run is enough
    // to ping the phone, and each posting stays its own paragraph.
    await postMatrix(st.room(), lines.join("\n\n"), { dryRun: DRY, actor: ACTOR });
  }
  const eventful = hits.length || seeded || fresh.length || failed.length;
  if (eventful)
    console.log(
      `sources ok ${results.length}, failed ${failed.length}${failed.length ? ` (${failed.slice(0, 5).join(", ")})` : ""}; ` +
        `new ${fresh.length}, posted ${hits.length}, seeded ${seeded}, jev ${bar.jevCalls}`,
    );
}

loadEnv();
const st = new State();
try {
  await run(st);
} finally {
  st.done();
}
