// Pure pieces of the swejobs recipe: which titles count, how postings are keyed, and
// one parser per job board API. No I/O here, so every rule is unit-tested.

export interface Posting {
  company: string;
  title: string;
  location: string;
  url: string;
  /** ISO time the employer published it, when the source says */
  postedAt: string | null;
  source: string;
}

/** A company board polled directly. `ats` picks the request and the parser. */
export interface Board {
  name: string;
  ats:
    | "greenhouse"
    | "lever"
    | "ashby"
    | "workday"
    | "smartrecruiters"
    | "amazon"
    | "eightfold"
    | "jibe"
    | "janestreet"
    | "google"
    | "sitemap"
    | "rss"
    | "deshaw"
    | "gem"
    | "rippling"
    | "workable"
    | "atlassian"
    | "meta";
  slug?: string;
  /** the endpoint, for boards that are not a slug on a shared host (Workday CXS, Eightfold, ...) */
  url?: string;
  /** Workday and Eightfold rank by relevance, not date, so a new posting can land past
   *  page one; fetch this many pages every run. */
  pages?: number;
  /** Poll at most every N minutes, for sites that rate-limit a per-minute poll (Meta
   *  answered 429 after about two hours of it). */
  every?: number;
}

/** Minutes to leave a source alone after its nth consecutive 429: 5, 10, 20, 40, 60. */
export function backoffMinutes(n: number): number {
  return Math.min(60, 5 * 2 ** Math.max(0, n - 1));
}

export interface Request {
  url: string;
  method: "GET" | "POST";
  body?: string;
}

// ---- what counts --------------------------------------------------------------

// "Intern", "Internship", "Co-op" as whole words ("internal", "international" do not match).
const INTERN_RE = /\b(intern(ship)?s?|co-?op)\b/i;
// Company boards list every discipline; keep software, quant, ML and data roles.
const ROLE_RE = new RegExp(
  [
    "software",
    "\\bswe\\b",
    "quant",
    "trad(?:ing|er)",
    "developer",
    "machine\\s+learning",
    "\\bml\\b",
    "\\bai\\b",
    "artificial\\s+intelligence",
    "data\\s+(?:science|scientist|engineer|infrastructure)",
    "research\\s+(?:engineer|scientist)",
    "back.?end",
    "front.?end",
    "full.?stack",
    "site\\s+reliability",
    "\\bsre\\b",
    "infrastructure",
    "platform",
    "security\\s+eng",
    "compiler",
    "kernel",
    "embedded\\s+software",
    "computer\\s+(?:science|vision)",
    "\\bnlp\\b",
    "devops",
    "mobile",
    "\\bios\\b",
    "android",
    "engineering\\s+intern",
    "^engineer",
    "product\\s+engineer",
  ].join("|"),
  "i",
);
const NOT_ROLE_RE =
  /\b(hardware|mechanical|electrical|manufacturing|sales|marketing|recruit\w*|legal|accounting|designer|people|operations intern)\b/i;
const YEAR_RE = /\b(20\d\d)\b/g;

// Hanz is an undergrad. A title that names only graduate degrees ("MS/PhD", "PhD Research
// Intern", "Master's Data Science Internship") is closed to him; one that also names a
// bachelor's ("BS/MS") is not. Letters-only lookarounds so "M.S." and "Ph.D." match.
const GRAD_RE =
  /(?<![a-z])(ph\.?\s?d|doctoral|doctorate|master'?s|ms|m\.s|msc|mba|postdoc\w*|graduate\s+(?:student|degree|program))(?![a-z])/i;
const UNDERGRAD_RE = /(?<![a-z])(bs|b\.s|bsc|ba|b\.a|bachelor'?s?|undergrad\w*)(?![a-z])/i;

/** Does the title restrict the role to master's/PhD students? */
export function gradOnly(title: string): boolean {
  return GRAD_RE.test(title) && !UNDERGRAD_RE.test(title);
}

/** Is this an internship we care about: intern + software/quant role + open to undergrads
 *  + not an old cycle. */
export function titleWanted(title: string): boolean {
  if (!INTERN_RE.test(title) || !ROLE_RE.test(title) || NOT_ROLE_RE.test(title) || gradOnly(title)) return false;
  const years = [...title.matchAll(YEAR_RE)].map((m) => Number(m[1]));
  return !years.length || Math.max(...years) >= 2027;
}

/** Simplify tags each listing with terms like "Summer 2027" and a category. Its titles
 *  often omit "intern" (the whole list is internships), so only the role is checked, and
 *  only for the broad data category, which is full of "Analytics Intern" roles. */
const SIMPLIFY_SWE = new Set(["Software", "Software Engineering", "Quant", "Quantitative Finance"]);
const SIMPLIFY_DATA = new Set(["AI/ML/Data", "Data Science, AI & Machine Learning"]);
export function simplifyWanted(x: { terms?: string[]; category?: string; title: string; degrees?: string[] }): boolean {
  const current = (x.terms ?? []).some((t) => [...t.matchAll(YEAR_RE)].some((m) => Number(m[1]) >= 2027));
  if (!current || NOT_ROLE_RE.test(x.title) || gradOnly(x.title)) return false;
  // Simplify tags degrees per listing; an untagged one is left to the title check.
  const degrees = x.degrees ?? [];
  if (degrees.length && !degrees.some((d) => /bachelor|associate/i.test(d))) return false;
  const cat = x.category ?? "";
  return SIMPLIFY_SWE.has(cat) || (SIMPLIFY_DATA.has(cat) && ROLE_RE.test(x.title));
}

// ---- identity -----------------------------------------------------------------

const SUFFIX_RE = /\b(inc|llc|lp|llp|ltd|corp|corporation|co|group|holdings|technologies|labs)\.?$/;

export function normCompany(name: string): string {
  let s = name
    .toLowerCase()
    .replace(/[^a-z0-9 ]/g, "")
    .replace(/\s+/g, " ")
    .trim();
  for (let prev = ""; prev !== s;) {
    prev = s;
    s = s.replace(SUFFIX_RE, "").trim();
  }
  return s.replace(/^the /, "").trim();
}

const TRACKING = ["utm_", "lever-", "gh_src", "ref", "src", "source"];

/** Stable id for a posting URL. The same job linked from several places shares its ATS
 *  job id, so prefer that; otherwise the URL without tracking parameters. */
export function canonicalKey(raw: string): string {
  let u: URL;
  try {
    u = new URL(raw);
  } catch {
    return `url:${raw}`;
  }
  const host = u.hostname.toLowerCase();
  const parts = u.pathname.split("/").filter(Boolean);
  const gh = u.searchParams.get("gh_jid");
  if (gh) return `gh:${gh}`;
  if (host.includes("greenhouse.io")) {
    const i = parts.indexOf("jobs");
    if (i >= 0 && /^\d+$/.test(parts[i + 1] ?? "")) return `gh:${parts[i + 1]}`;
  }
  if (host.includes("lever.co") && parts.length >= 2) return `lever:${parts[1]}`;
  if (host.includes("ashbyhq.com") && parts.length >= 2) return `ashby:${parts[1]}`;
  if (host.includes("myworkdayjobs.com") && parts.length) return `wd:${host.split(".")[0]}:${parts[parts.length - 1]}`;
  const kept = [...u.searchParams.entries()]
    .filter(([k]) => !TRACKING.some((t) => k.toLowerCase().startsWith(t)))
    .sort(([a], [b]) => a.localeCompare(b));
  const q = new URLSearchParams(kept).toString();
  return `url:${host}${u.pathname.replace(/\/$/, "")}${q ? `?${q}` : ""}`;
}

/** Same company + same title = same job, whichever list or location it came from. */
export function identity(p: { company: string; title: string }): string {
  return `${normCompany(p.company)}|${p.title.toLowerCase().replace(/\s+/g, " ").trim()}`;
}

function cleanTitle(s: string): string {
  return s
    .replace(/[\u{1F100}-\u{1FAFF}☀-➿️]/gu, "")
    .replace(/\s+/g, " ")
    .trim();
}

function iso(v: unknown): string | null {
  if (v === null || v === undefined || v === "") return null;
  const d = typeof v === "number" ? new Date(v < 1e12 ? v * 1000 : v) : new Date(String(v));
  return Number.isNaN(d.getTime()) ? null : d.toISOString();
}

// ---- boards -------------------------------------------------------------------

/** Source name in state and logs: the slug, or the company for one-off endpoints. */
export function boardId(b: Board): string {
  return `${b.ats}:${b.slug ?? normCompany(b.name).replace(/ /g, "-")}`;
}

export function boardRequests(b: Board): Request[] {
  const pages = Array.from({ length: b.pages ?? 1 }, (_, i) => i);
  const slug = encodeURIComponent(b.slug ?? "");
  switch (b.ats) {
    case "greenhouse":
      return [{ method: "GET", url: `https://boards-api.greenhouse.io/v1/boards/${slug}/jobs` }];
    case "lever":
      return [{ method: "GET", url: `https://api.lever.co/v0/postings/${slug}?mode=json` }];
    case "ashby":
      return [{ method: "GET", url: `https://api.ashbyhq.com/posting-api/job-board/${slug}` }];
    case "smartrecruiters":
      return [{ method: "GET", url: `https://api.smartrecruiters.com/v1/companies/${slug}/postings?limit=100` }];
    case "gem":
      return [{ method: "GET", url: `https://api.gem.com/job_board/v0/${slug}/job_posts/` }];
    case "rippling":
      return [{ method: "GET", url: `https://api.rippling.com/platform/api/ats/v1/board/${slug}/jobs` }];
    case "workable":
      return [{ method: "GET", url: `https://apply.workable.com/api/v1/widget/accounts/${slug}` }];
    case "amazon":
      return [
        {
          method: "GET",
          url: "https://www.amazon.jobs/en/search.json?base_query=intern&category%5B%5D=software-development&result_limit=100&sort=recent",
        },
      ];
    case "workday":
      return pages.map((i) => ({
        method: "POST",
        url: b.url!,
        body: JSON.stringify({ appliedFacets: {}, limit: 20, offset: 20 * i, searchText: "intern" }),
      }));
    case "eightfold":
      return pages.map((i) => ({ method: "GET", url: b.url!.replace(/([?&]start=)\d+/, `$1${10 * i}`) }));
    default:
      return [{ method: "GET", url: b.url! }];
  }
}

/** Parse one response from a board into postings we want (titles already filtered). */
export function parseBoard(b: Board, text: string, now = new Date()): Posting[] {
  const source = boardId(b);
  const out: Posting[] = [];
  const add = (title: string, url: string, location: string | undefined, postedAt: string | null) => {
    title = cleanTitle(title ?? "");
    if (url && titleWanted(title)) out.push({ company: b.name, title, location: location ?? "", url, postedAt, source });
  };
  const json = () => JSON.parse(text);
  switch (b.ats) {
    case "greenhouse":
      for (const j of json().jobs ?? []) add(j.title, j.absolute_url, j.location?.name, iso(j.first_published ?? j.updated_at));
      break;
    case "lever":
      for (const j of json() ?? []) add(j.text, j.hostedUrl, j.categories?.location, iso(j.createdAt));
      break;
    case "ashby":
      for (const j of json().jobs ?? []) if (j.isListed !== false) add(j.title, j.jobUrl ?? j.applyUrl, j.location, iso(j.publishedAt));
      break;
    case "smartrecruiters":
      for (const j of json().content ?? [])
        add(
          j.name,
          `https://jobs.smartrecruiters.com/${b.slug}/${j.id}`,
          j.location?.fullLocation ?? j.location?.city,
          iso(j.releasedDate),
        );
      break;
    case "gem":
      for (const j of json() ?? []) add(j.title, j.absolute_url, j.location?.name, iso(j.first_published_at ?? j.created_at));
      break;
    case "rippling":
      for (const j of json() ?? []) add(j.name, j.url, j.workLocation?.label, null);
      break;
    case "meta":
      // One GraphQL response line; ids only, no dates.
      for (const j of JSON.parse(text.split("\n")[0]).data?.job_search_with_featured_jobs?.all_jobs ?? [])
        add(j.title, `https://www.metacareers.com/jobs/${j.id}/`, (j.locations ?? []).join("; "), null);
      break;
    case "workable":
      for (const j of json().jobs ?? []) add(j.title, j.url, [j.city, j.country].filter(Boolean).join(", "), iso(j.published_on));
      break;
    case "atlassian":
      for (const j of json() ?? []) add(j.title, j.applyUrl ?? j.portalJobPost?.portalUrl, (j.locations ?? []).join("; "), null);
      break;
    case "amazon":
      for (const j of json().jobs ?? [])
        add(j.title, `https://www.amazon.jobs${j.job_path}`, j.normalized_location ?? j.location, iso(j.posted_date));
      break;
    case "workday": {
      const origin = new URL(b.url!);
      // .../wday/cxs/{tenant}/{site}/jobs  ->  https://host/{site}{externalPath}
      const site = origin.pathname.split("/")[4];
      for (const j of json().jobPostings ?? [])
        add(j.title, `${origin.origin}/${site}${j.externalPath}`, j.locationsText, workdayPosted(j.postedOn, now));
      break;
    }
    case "eightfold": {
      const d = json();
      const origin = new URL(b.url!).origin;
      for (const j of d.positions ?? d.data?.positions ?? []) {
        const path = j.canonicalPositionUrl ?? j.positionUrl ?? "";
        add(
          j.name,
          path.startsWith("http") ? path : origin + path,
          (j.locations ?? [j.location]).filter(Boolean).join("; "),
          iso(j.postedTs ?? j.t_create),
        );
      }
      break;
    }
    case "jibe": {
      const origin = new URL(b.url!).origin;
      for (const { data: j } of json().jobs ?? []) add(j.title, `${origin}/jobs/${j.req_id}`, j.full_location, iso(j.posted_date));
      break;
    }
    case "janestreet":
      // Intern titles here never say "intern"; the availability field does.
      for (const j of json() ?? [])
        if (/intern|co-?op/i.test(j.availability ?? ""))
          add(`${j.position} (${j.availability})`, `https://www.janestreet.com/join-jane-street/position/${j.id}/`, j.city, null);
      break;
    case "google": {
      const m = text.match(/AF_initDataCallback\(\{key: 'ds:1', hash: '[^']*', data:([\s\S]*?), sideChannel: \{\}\}\);/);
      if (!m) throw new Error("google: results payload not found");
      for (const j of JSON.parse(m[1])[0] ?? [])
        add(
          j[1],
          `https://www.google.com/about/careers/applications/jobs/results/${j[0]}`,
          (j[9] ?? []).map((l: any[]) => l[0]).join("; "),
          iso(j[12]?.[0]),
        );
      break;
    }
    case "sitemap":
      // Citadel's career sitemap: only a URL slug per job, e.g. .../details/software-engineer-intern-us/
      for (const [, loc, lastmod] of text.matchAll(/<loc>([^<]+)<\/loc>(?:\s*<lastmod>([^<]+)<\/lastmod>)?/g)) {
        const slug = loc.split("/").filter(Boolean).pop() ?? "";
        if (!loc.includes("/details/")) continue;
        add(
          slug.replace(/-/g, " ").replace(/\b\w/g, (c) => c.toUpperCase()),
          loc,
          "",
          iso(lastmod),
        );
      }
      break;
    case "rss":
      for (const [, item] of text.matchAll(/<item>([\s\S]*?)<\/item>/g)) {
        const tag = (t: string) => item.match(new RegExp(`<${t}>(?:<!\\[CDATA\\[)?([\\s\\S]*?)(?:\\]\\]>)?</${t}>`))?.[1]?.trim() ?? "";
        add(tag("title"), tag("link"), tag("description"), iso(tag("pubDate")));
      }
      break;
    case "deshaw": {
      const m = text.match(/<script id="__NEXT_DATA__"[^>]*>([\s\S]*?)<\/script>/);
      if (!m) throw new Error("deshaw: __NEXT_DATA__ not found");
      for (const { data: j } of JSON.parse(m[1]).props?.pageProps?.internships ?? [])
        add(
          j.displayName,
          `https://www.deshaw.com/careers/${j.jobUrl}`,
          (j.jobMetadata?.jobLocations ?? []).map((l: any) => l.name).join("; "),
          null,
        );
      break;
    }
  }
  return out;
}

/** Workday says "Posted Today", "Posted Yesterday", "Posted 3 Days Ago", "Posted 30+ Days Ago". */
export function workdayPosted(s: string | undefined, now: Date): string | null {
  if (!s) return null;
  const day = 86400_000;
  if (/today/i.test(s)) return new Date(now.getTime()).toISOString();
  if (/yesterday/i.test(s)) return new Date(now.getTime() - day).toISOString();
  const m = s.match(/(\d+)\+?\s+days?/i);
  return m ? new Date(now.getTime() - Number(m[1]) * day).toISOString() : null;
}

// ---- Meta ------------------------------------------------------------------------
// metacareers.com has no public API. Its search page carries an anti-CSRF token (LSD),
// and its GraphQL query is addressed by a doc_id that lives in a JS bundle and rotates
// with Meta's deploys, so the recipe caches the doc_id and rediscovers it on failure.

export const META_PAGE = "https://www.metacareers.com/jobsearch/?q=intern";
export const META_GRAPHQL = "https://www.metacareers.com/graphql";
export const META_BROWSER_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36";

export function metaLsd(html: string): string | null {
  return html.match(/"LSD",\[\],\{"token":"([^"]+)"/)?.[1] ?? null;
}

export function metaScripts(html: string): string[] {
  return [...new Set([...html.matchAll(/src="(https:\/\/static[^"]+\.js[^"]*)"/g)].map((m) => m[1].replace(/&amp;/g, "&")))];
}

export function metaDocId(js: string): string | null {
  return (
    js.match(/CareersJobSearchResultsDataQuery_candidate_portalRelayOperation",\[\],\(function\([^)]*\)\{[^}]*?"(\d{10,})"/)?.[1] ?? null
  );
}

export function metaSearchBody(lsd: string, docId: string): string {
  const variables = {
    isLoggedIn: false,
    search_input: {
      q: "intern",
      divisions: [],
      offices: [],
      roles: [],
      leadership_levels: [],
      saved_jobs: [],
      saved_searches: [],
      sub_teams: [],
      teams: [],
      is_leadership: false,
      is_remote_only: false,
      sort_by_new: true,
      results_per_page: null,
    },
    viewasUserID: null,
  };
  return new URLSearchParams({
    lsd,
    doc_id: docId,
    fb_api_req_friendly_name: "CareersJobSearchResultsDataQuery",
    variables: JSON.stringify(variables),
  }).toString();
}

// ---- community lists ------------------------------------------------------------

export const SIMPLIFY_URL = "https://raw.githubusercontent.com/SimplifyJobs/Summer2027-Internships/dev/.github/scripts/listings.json";
export const NUFT_URL = "https://raw.githubusercontent.com/northwesternfintech/2027QuantInternships/main/README.md";

export function parseSimplify(text: string): Posting[] {
  const out: Posting[] = [];
  for (const x of JSON.parse(text) as any[]) {
    if (!x.active || !x.is_visible || !simplifyWanted(x)) continue;
    out.push({
      company: String(x.company_name).trim(),
      title: cleanTitle(x.title),
      location: (x.locations ?? []).join("; ").slice(0, 120),
      url: x.url,
      postedAt: iso(x.date_posted),
      source: "simplify",
    });
  }
  return out;
}

const NUFT_ROLES: Record<string, string> = {
  QR: "Quant Research Intern",
  QD: "Quant Developer Intern",
  QT: "Quant Trading Intern",
  SWE: "Software Engineering Intern",
};

/** NUFT's README is generated: '## Firm' sections, each with a |Role|Links| table whose
 *  cells hold [✅ label](url) links (❌ = closed). Hardware rows are skipped. */
export function parseNuft(md: string): Posting[] {
  const out: Posting[] = [];
  let company = "";
  for (const raw of md.split("\n")) {
    const line = raw.trim();
    if (line.startsWith("## ")) {
      company = line.slice(3).trim();
      continue;
    }
    if (!company || company === "Contributing" || company === "Using This Repository" || !/^\|.*\|$/.test(line)) continue;
    const cols = line
      .split("|")
      .slice(1, -1)
      .map((c) => c.trim());
    const role = NUFT_ROLES[cols[0]];
    if (cols.length !== 2 || !role) continue;
    for (const [, label, url] of cols[1].matchAll(/\[([^\]]*)\]\(([^)]+)\)/g)) {
      if (label.includes("❌")) continue;
      const tag = label.replace("✅", "").trim();
      out.push({ company, title: tag ? `${role} (${tag})` : role, location: "", url: url.trim(), postedAt: null, source: "nuft" });
    }
  }
  return out;
}

// ---- message --------------------------------------------------------------------

export function ago(postedAt: string | null, now: Date): string {
  if (!postedAt) return "";
  const mins = Math.max(0, Math.round((now.getTime() - new Date(postedAt).getTime()) / 60_000));
  if (mins < 60) return `posted ${mins}m ago`;
  if (mins < 48 * 60) return `posted ${Math.round(mins / 60)}h ago`;
  return `posted ${new Date(postedAt).toLocaleDateString("en-US", { month: "short", day: "numeric" })}`;
}
