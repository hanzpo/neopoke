// The public demo (?demo): a fake API with sample data for a made-up CS student, so the
// board can be looked at without signing in or reaching the tailnet.
import type { Api, BrowserTab, ReaderEntry, ReaderFeed, ReaderFilter, LiveIn, TermIn, Job, JobMove, JobProfile, Project, TabInput, TabMessage, LiveLogin, Logins, Setting, SiteLogin, Task, TranscriptEntry } from "./api.ts";

const now = Date.now();
const iso = (minAgo: number) => new Date(now - minAgo * 60_000).toISOString();
const base = {
  hidden: 0,
  title: null,
  summary: null as string | null,
  context: null,
  result: null,
  error: null,
  finished_at: null,
  window: "window:01a0003",
  pr: null as Task["pr"],
  agent: "claude" as string | null,
  agent_name: "Claude" as string | undefined,
  cwd: null,
  progress: null,
  attach: 'rex do session.select session_id="$(rex -S devbox session inspect agent --json | jq -r .session_id)" window_id=window:01a0003',
};

let demoProjects: Project[] = [
  {
    full_name: "alexk/hq",
    owner: "alexk",
    name: "hq",
    description: "Personal assistant and task board",
    homepage: "https://hq.example.com",
    default_branch: "main",
    private: true,
    archived: false,
    fork: false,
    pushed_at: iso(12),
    ci_status: "passing",
    open_prs: [
      { number: 14, title: "Usage panel on the board", url: "https://github.com/alexk/hq/pull/14", state: "draft", checks: "pending", branch: "usage-panel", updated_at: iso(10) },
    ],
    hosts: ["ec2", "mac"],
    pinned: true,
    default_host: "ec2",
    default_agent: "",
    synced_at: iso(2),
  },
  {
    full_name: "alexk/budget",
    owner: "alexk",
    name: "budget",
    description: "Web app over a plain-text budget journal",
    homepage: "https://budget.example.com",
    default_branch: "main",
    private: true,
    archived: false,
    fork: false,
    pushed_at: iso(240),
    ci_status: "passing",
    open_prs: [
      { number: 9, title: "Auto-categorize recurring coffee shops", url: "https://github.com/alexk/budget/pull/9", state: "open", checks: "passing", branch: "neo/task-61", updated_at: iso(90) },
    ],
    hosts: ["ec2", "mac"],
    pinned: true,
    default_host: "ec2",
    default_agent: "",
    synced_at: iso(2),
  },
  {
    full_name: "alexk/campus-map",
    owner: "alexk",
    name: "campus-map",
    description: "Map of study spots on campus",
    homepage: "https://map.example.com",
    default_branch: "main",
    private: false,
    archived: false,
    fork: false,
    pushed_at: iso(2800),
    ci_status: "passing",
    open_prs: [],
    hosts: ["mac"],
    pinned: false,
    default_host: "mac",
    default_agent: "",
    synced_at: iso(2),
  },
  {
    full_name: "alexk/macros",
    owner: "alexk",
    name: "macros",
    description: "iOS calorie and macro tracker",
    homepage: "",
    default_branch: "main",
    private: true,
    archived: false,
    fork: false,
    pushed_at: iso(5400),
    ci_status: "",
    open_prs: [],
    hosts: ["mac"],
    pinned: false,
    default_host: "mac",
    default_agent: "claude",
    synced_at: iso(2),
  },
];

const demoFeeds: ReaderFeed[] = [
  { id: 1, title: "Simon Willison's Weblog", site_url: "https://simonwillison.net/", feed_url: "https://simonwillison.net/atom/everything/", parsing_error_count: 0, parsing_error_message: "" },
  { id: 2, title: "Dan Luu", site_url: "https://danluu.com/", feed_url: "https://danluu.com/atom.xml", parsing_error_count: 0, parsing_error_message: "" },
  { id: 3, title: "Julia Evans", site_url: "https://jvns.ca/", feed_url: "https://jvns.ca/atom.xml", parsing_error_count: 2, parsing_error_message: "Unable to fetch this resource (Status Code = 503)" },
];
const para = "<p>Most of what makes a system feel fast is not the hot loop. It is the long tail of small waits that nobody owns: a DNS lookup here, a cold cache there, a lock held one call too long.</p>";
let demoEntries: ReaderEntry[] = [
  ["Notes on running a feed reader on a small box", 1, 25, "unread", false],
  ["Latency is a product decision", 2, 140, "unread", true],
  ["Some notes on debugging DNS", 3, 600, "unread", false],
  ["What I learned from reading every postmortem for a year", 2, 1500, "read", false],
  ["Datasette plugins and the long tail of tools", 1, 3000, "read", true],
].map(([title, feed, min, status, starred], i) => ({
  id: 100 + i,
  title: title as string,
  url: `https://example.com/post/${i}`,
  author: "",
  content: feed === 3 ? "" : `${para}<h2>Measure first</h2>${para}<pre><code>curl -w "%{time_total}" https://example.com</code></pre>${para}<blockquote>Make it work, then make it fast.</blockquote>${para}`,
  published_at: iso(min as number),
  status: status as ReaderEntry["status"],
  starred: starred as boolean,
  reading_time: 4,
  feed: { id: feed as number, title: demoFeeds[(feed as number) - 1].title, site_url: demoFeeds[(feed as number) - 1].site_url },
}));
const tasks: Task[] = [
  {
    ...base,
    id: 71,
    title: "Usage panel for the agents board",
    summary: "Claude 5-hour and weekly limits plus Go spend, on the board",
    kind: "durable",
    host: "ec2",
    status: "running",
    repo: "alexk/hq",
    branch: "neo/task-71",
    worktree: "/home/ubuntu/projects/.worktrees/hq/task-71",
    worktree_state: "active",
    goal: "add a usage panel to the agents board: claude 5-hour and weekly limits from the status line, go spend from pi's usage",
    cwd: "/home/ubuntu/projects/.worktrees/hq/task-71",
    progress: "Claude is working",
    pr: { url: "https://github.com/alexk/hq/pull/14", repo: "alexk/hq", number: 14, title: "Usage panel on the board", state: "draft", checks: "pending", branch: "usage-panel" },
    created_at: iso(14),
    started_at: iso(13),
  },
  {
    ...base,
    id: 74,
    title: "Fix payee dedupe on reload",
    kind: "durable",
    host: "ec2",
    status: "backlog",
    repo: "alexk/budget",
    goal: "fix learned payees duplicating when the inbox reloads twice quickly",
    window: null,
    attach: null,
    created_at: iso(45),
    started_at: null,
  },
  {
    ...base,
    id: 70,
    title: "Deterministic job scraper backoff",
    agent: "codex",
    agent_name: "Codex",
    kind: "durable",
    host: "mac",
    status: "blocked",
    goal: "fix the flaky job scraper etag test and make the retry backoff deterministic",
    cwd: "~/projects/hq",
    progress:
      "waiting on you: should the 429 backoff reset after a success, or only after an hour of quiet? the current test assumes the first.",
    created_at: iso(52),
    started_at: iso(50),
  },
  {
    ...base,
    id: 73,
    title: "React basics showcase app",
    kind: "durable",
    host: "ec2",
    status: "awaiting",
    goal: "write me a quick react app that showcases the basics of react, commit and push to my github",
    cwd: "/home/ubuntu/projects/react-basics",
    result: "The production build succeeds and the README lists each concept with its file. Opened a PR on github.com/alexk/react-basics.",
    pr: { url: "https://github.com/alexk/react-basics/pull/1", repo: "alexk/react-basics", number: 1, title: "React basics showcase", state: "open", checks: "passing", branch: "basics" },
    progress: "Finished its turn; awaiting instructions",
    created_at: iso(30),
    started_at: iso(29),
  },
  {
    ...base,
    id: 69,
    kind: "durable",
    host: "ec2",
    status: "queued",
    goal: "port the algorithms study site's practice sets to the stats course site",
    window: null,
    created_at: iso(2),
    started_at: null,
  },
  {
    ...base,
    id: 66,
    kind: "durable",
    host: "ec2",
    status: "done",
    goal: "upgrade every repo's node pin to 26 and fix whatever breaks",
    cwd: "/home/ubuntu/projects/repos",
    result: "all four repos are on node 26; ci is green.",
    created_at: iso(300),
    started_at: iso(298),
    finished_at: iso(240),
  },
  {
    ...base,
    id: 62,
    kind: "durable",
    host: "ec2",
    status: "failed",
    goal: "migrate the browser sidecar to playwright",
    window: null,
    error: "its Rex window is gone",
    created_at: iso(900),
    started_at: iso(890),
    finished_at: iso(600),
  },
  {
    ...base,
    id: 72,
    title: "Stats midterm date and coverage",
    kind: "ephemeral",
    agent: null,
    agent_name: undefined,
    host: null,
    status: "running",
    goal: "when is the stats midterm and what does it cover",
    window: null,
    attach: null,
    progress: "reading the course site",
    created_at: iso(1),
    started_at: iso(1),
  },
  {
    ...base,
    id: 68,
    kind: "ephemeral",
    agent: null,
    agent_name: undefined,
    host: null,
    status: "done",
    goal: "summarise the email from the career office about interview scheduling",
    window: null,
    attach: null,
    result: "interviews open monday at 9; you have two slots to book by friday.",
    created_at: iso(80),
    started_at: iso(80),
    finished_at: iso(78),
  },
  {
    ...base,
    id: 67,
    kind: "ephemeral",
    agent: null,
    agent_name: undefined,
    host: null,
    status: "done",
    goal: "find the due date for databases assignment 3",
    window: null,
    attach: null,
    result: "friday oct 10, 11:59pm on the course site.",
    created_at: iso(130),
    started_at: iso(130),
    finished_at: iso(129),
  },
];

const transcript: TranscriptEntry[] = [
  {
    ts: iso(13),
    role: "user",
    kind: "text",
    text: tasks[0]!.goal + "\n\nYou are durable task #71, started by neo from chat.",
  },
  {
    ts: iso(13),
    role: "assistant",
    kind: "text",
    text: "I'll start by looking at how the board gets its data and where usage could come from.",
  },
  { ts: iso(13), role: "user", kind: "text", text: "the usage card should look like this", images: ["demo.svg"] },
  { ts: iso(12), role: "assistant", kind: "tool", text: 'Read {"file_path":"apps/agent/src/daemon/board.ts"}' },
  { ts: iso(12), role: "user", kind: "result", text: "// The agents board's API…" },
  { ts: iso(12), role: "assistant", kind: "tool", text: 'Grep {"pattern":"rate_limits","path":"apps"}' },
  { ts: iso(12), role: "user", kind: "result", text: "No matches found" },
  {
    ts: iso(11),
    role: "assistant",
    kind: "text",
    text: "Two sources:\n\n- **Claude**: the status line receives `rate_limits.five_hour` and `seven_day` on every refresh.\n- **Go**: pi records `usage` per message; summing cost by model gives the month so far.\n\nI'll add a `/usage` endpoint that reads both.",
  },
  {
    ts: iso(10),
    role: "user",
    kind: "compact",
    text: "This session is being continued from a previous conversation that ran out of context.\n\nSummary:\n1. **Primary request**: show Claude and Go usage on the board.",
  },
  { ts: iso(10), role: "assistant", kind: "tool", text: 'Edit {"file_path":"apps/agent/src/daemon/board.ts"}' },
  { ts: iso(10), role: "user", kind: "result", text: "ok" },
  { ts: iso(9), role: "assistant", kind: "tool", text: 'Bash {"command":"pnpm test"}' },
];

const chat = (minAgo: number, goal: string, steps: [TranscriptEntry["role"], TranscriptEntry["kind"], string][]): TranscriptEntry[] => [
  { ts: iso(minAgo), role: "user", kind: "text", text: goal },
  ...steps.map(([role, kind, text], i) => ({ ts: iso(Math.max(0, minAgo - 1 - i)), role, kind, text })),
];

const chats: Record<number, TranscriptEntry[]> = {
  70: chat(50, "fix the flaky job scraper etag test and make the retry backoff deterministic", [
    ["assistant", "text", "I'll run the etag test a few times to see how it fails."],
    ["assistant", "tool", 'Bash {"command":"go test ./internal/jobscraper -run TestETag -count=20"}'],
    ["user", "result", "--- FAIL: TestETag (0.02s)\n    etag_test.go:48: retry fired at 0s, want after 2s\nFAIL (3 of 20)"],
    ["assistant", "tool", 'Read {"file_path":"apps/agent/internal/jobscraper/backoff.go"}'],
    ["user", "result", "func (b *Backoff) Next() time.Duration { return b.base*time.Duration(1<<b.n) + jitter() }"],
    [
      "assistant",
      "text",
      "The test fails because the backoff adds random jitter and reads the wall clock. I can inject the clock and the jitter source so the test sets both.\n\nOne question first: **should the 429 backoff reset after one success, or only after an hour with no 429s?** The current test assumes the first.",
    ],
  ]),
  73: chat(29, "write me a quick react app that showcases the basics of react, commit and push to my github", [
    ["assistant", "text", "I'll make a Vite app with one page per concept: state, effects, props, lists and forms."],
    ["assistant", "tool", 'Bash {"command":"pnpm create vite react-basics --template react-ts"}'],
    ["user", "result", "Done. Now run: cd react-basics && pnpm install"],
    ["assistant", "tool", 'Write {"file_path":"src/concepts/State.tsx"}'],
    ["user", "result", "ok"],
    ["assistant", "tool", 'Bash {"command":"pnpm build && gh pr create --fill"}'],
    ["user", "result", "✓ built in 812ms\nhttps://github.com/alexk/react-basics/pull/1"],
    ["assistant", "text", "The production build succeeds and the README lists each concept with its file. Opened a PR on github.com/alexk/react-basics."],
  ]),
  66: chat(298, "upgrade every repo's node pin to 26 and fix whatever breaks", [
    ["assistant", "tool", 'Bash {"command":"grep -rl \"\\\"node\\\"\" */package.json */.nvmrc"}'],
    ["user", "result", "hq/.nvmrc\nportfolio/.nvmrc\nreact-basics/package.json\nstudy/package.json"],
    ["assistant", "text", "Four repos pin Node. I'll bump each one and run its tests."],
    ["assistant", "tool", 'Bash {"command":"pnpm -r test"}'],
    ["user", "result", "study: 1 failing (fetch is now global; the polyfill conflicts)"],
    ["assistant", "tool", 'Edit {"file_path":"study/src/fetch.ts"}'],
    ["user", "result", "ok"],
    ["assistant", "text", "All four repos are on Node 26; CI is green."],
  ]),
  62: chat(890, "migrate the browser sidecar to playwright", [
    ["assistant", "text", "I'll replace the Puppeteer calls in the sidecar with Playwright and keep the same HTTP API."],
    ["assistant", "tool", 'Grep {"pattern":"puppeteer","path":"apps/agent"}'],
    ["user", "result", "apps/agent/sidecar/browser.ts: 14 matches"],
    ["assistant", "tool", 'Edit {"file_path":"apps/agent/sidecar/browser.ts"}'],
    ["user", "result", "ok"],
  ]),
  68: chat(120, "summarise the email from the career office about interview scheduling", [
    ["assistant", "tool", 'search_mail {"query":"from:careers interview scheduling"}'],
    ["user", "result", "1 thread: Interview scheduling opens Monday"],
    ["assistant", "text", "Interviews open Monday at 9. You have two slots to book by Friday."],
  ]),
  67: chat(400, "find the due date for databases assignment 3", [
    ["assistant", "tool", 'fetch_page {"url":"https://courses.example.edu/databases/assignments"}'],
    ["user", "result", "Assignment 3 · Due Fri Oct 10, 11:59 PM"],
    ["assistant", "text", "Friday Oct 10, 11:59pm on the course site."],
  ]),
};

const screen = `╭───────────────────────────────────────────────╮
│ ✻ Welcome to Claude Code                      │
╰───────────────────────────────────────────────╯

> add a usage panel to the agents board

● Bash(pnpm test)
  ⎿  apps/agent test: ℹ pass 94
     apps/agent test: ℹ fail 0

● Update(apps/agent/src/daemon/board.ts)

✶ Working… (esc to interrupt)

  ⏵⏵ bypass permissions on (shift+tab to cycle)`;

const ok = async (message: string) => ({ message });

// One login waiting on the Duo passcode; entering any code lets it finish a few seconds later.
const sec = (minAgo: number) => (now - minAgo * 60_000) / 1000;
const sites: SiteLogin[] = [
  {
    site: "university",
    hosts: ["portal.example.edu"],
    loginUrl: "https://portal.example.edu/login",
    doneOrigin: "https://portal.example.edu",
    credentialsSite: "university",
    credentials: true,
    running: null,
    waitingForCode: false,
    pausedUntil: null,
    last: { started: iso(185), finished: iso(184), ok: true, message: "logged into portal.example.edu (6.1s)", asked: false },
    session: { loggedIn: true, at: iso(42), how: "check" },
  },
  {
    site: "university-courses",
    hosts: ["courses.example.edu"],
    loginUrl: "https://courses.example.edu/d2l/login?target=%2fd2l%2fhome",
    doneOrigin: "https://courses.example.edu",
    credentialsSite: "university",
    credentials: true,
    running: iso(0.6),
    waitingForCode: true,
    pausedUntil: null,
    last: { started: iso(400), finished: iso(396), ok: false, message: "login to courses.example.edu failed: timed out waiting for the Duo passcode", asked: false },
    session: { loggedIn: false, at: iso(0.7), how: "expired" },
  },
];
const live: LiveLogin = {
  site: "university-courses",
  url: sites[1]!.loginUrl,
  running: true,
  phase: "code",
  started_at: sec(0.6),
  finished_at: null,
  ok: null,
  error: null,
  shot_at: sec(0.05),
  steps: [
    { at: sec(0.6), text: "Opening courses.example.edu/d2l/login" },
    { at: sec(0.55), text: "On sso.example.edu/idp/profile/SAML2/Redirect/SSO" },
    { at: sec(0.54), text: "Typed the username (alexk)" },
    { at: sec(0.5), text: "Typed the password" },
    { at: sec(0.45), text: "On api-1234.duosecurity.com/frame/v4/auth/prompt" },
    { at: sec(0.42), text: "Duo texted you a passcode" },
  ],
};
let codeAt = 0;
function demoLogins(): Logins {
  if (codeAt && Date.now() - codeAt > 3000) {
    const s = sites[1]!;
    Object.assign(s, { running: null, waitingForCode: false, session: { loggedIn: true, at: new Date().toISOString(), how: "login" } });
    s.last = { started: s.last!.started, finished: new Date().toISOString(), ok: true, message: "logged into courses.example.edu (41s)", asked: true };
    if (live.running) {
      live.steps.push({ at: Date.now() / 1000, text: "Signed in, on courses.example.edu/d2l/home" });
      Object.assign(live, { running: false, phase: "done", ok: true, finished_at: Date.now() / 1000, shot_at: Date.now() / 1000 });
    }
  }
  return { sites: structuredClone(sites), live: structuredClone(live), browser: true };
}
const loginShot = (done: boolean) =>
  new Blob(
    [
      `<svg xmlns="http://www.w3.org/2000/svg" width="800" height="600" font-family="Helvetica, Arial, sans-serif"><rect width="800" height="600" fill="#f4f5f7"/>` +
        (done
          ? `<rect width="800" height="56" fill="#1f2a44"/><text x="24" y="35" fill="#fff" font-size="18">Courses · Home</text><rect x="24" y="84" width="752" height="120" rx="8" fill="#fff"/><text x="44" y="124" font-size="16" fill="#333">My courses</text><rect x="44" y="144" width="200" height="40" rx="4" fill="#dfe6f3"/><rect x="264" y="144" width="200" height="40" rx="4" fill="#dfe6f3"/>`
          : `<rect x="200" y="90" width="400" height="400" rx="10" fill="#fff" stroke="#dde1e6"/><text x="400" y="160" text-anchor="middle" font-size="22" fill="#222">Enter your passcode</text><text x="400" y="196" text-anchor="middle" font-size="14" fill="#666">We sent a text to ••• ••• 1234</text><rect x="250" y="236" width="300" height="48" rx="6" fill="#fff" stroke="#9aa3ad"/><rect x="250" y="310" width="300" height="46" rx="6" fill="#1a6ed8"/><text x="400" y="339" text-anchor="middle" font-size="16" fill="#fff">Verify</text><text x="400" y="410" text-anchor="middle" font-size="13" fill="#1a6ed8">Other options</text>`) +
        `</svg>`,
    ],
    { type: "image/svg+xml" },
  );

const notes: Record<string, string> = {
  "to do.md": `---
tags: [personal]
---
# To do

## now
- [ ] algorithms assignment [due:: ${day(2)}] ^alga
  - [ ] read the spec
  - [x] set up the repo
- [ ] study for stats midterm [due:: ${day(4)}]
- [ ] sign up for the spring hackathon [agent:: 73] ^hack
- [ ] book office hours for the databases project
- [x] renew library books

## this term
- [ ] read a systems design book
- [ ] build a small neural net from scratch
- [ ] toy interpreter: finish the tokenizer

## career
- [ ] practice interview problems
- [ ] update portfolio site
`,
  "areas/goals.md": "# Goals\n\n## This term\n\n- Get above 85 in algorithms and databases\n- Ship the [[model router]] side project\n- Land a summer internship\n\n## Habits\n\n- Gym three times a week\n- Read 30 minutes before bed\n",
  "areas/school/algorithms.md": "# Algorithms\n\nDesign and analysis of algorithms.\n\n- Midterm: Oct 30, 7pm, Room 101\n- Assignments due Fridays at 5pm\n- Late policy: 2 slip days per term\n\nSee [[goals]] for targets.\n",
  "areas/school/statistics.md": "# Statistics\n\n- Quizzes on the course site every second week\n",
  "projects/model router.md": "# Model router\n\nRoute cheap turns to the small model, keep the big one for work.\n\n```ts\nconst pick = (turn) => (turn.length < 400 ? small : big);\n```\n",
  "inbox/winter break flights.md": "# Flights home for winter break, Dec 22 to Jan 2\n\n| Airline | Price | Stops |\n|---|---|---|\n| Airline A | $480 | 0 |\n| Airline B | $410 | 1 |\n| Airline C | $520 | 0 |\n",
};

function day(n: number) {
  return new Date(now + n * 86400_000).toISOString().slice(0, 10);
}

function demoTodos() {
  const text = notes["to do.md"]!;
  const items: import("./api.ts").Todo[] = [];
  let heading: string[] = [];
  text.split("\n").forEach((l, i) => {
    const h = /^(#+)\s+(.*)$/.exec(l);
    if (h) {
      heading = h[1]!.length === 1 ? [h[2]!] : [heading[0] ?? "To do", h[2]!];
      return;
    }
    const m = /^(\s*)- \[( |x)\] (.*)$/.exec(l);
    if (!m) return;
    let body = m[3]!;
    const id = /\s\^([a-z0-9-]+)$/.exec(body)?.[1] ?? null;
    body = body.replace(/\s\^[a-z0-9-]+$/, "");
    const fields: Record<string, string> = {};
    body = body.replace(/\s*\[([a-z]+):: ([^\]]*)\]/g, (_x, k: string, v: string) => ((fields[k] = v), "")).trim();
    const task = fields.agent ? tasks.find((t) => String(t.id) === fields.agent) : undefined;
    items.push({
      path: "to do.md",
      line: i + 1,
      id,
      text: body,
      done: m[2] === "x",
      fields,
      heading,
      indent: m[1]!.length ? 1 : 0,
      ...(task ? { task: { id: task.id, status: task.status, kind: task.kind, title: task.title, progress: task.progress } } : {}),
    });
  });
  return items;
}

let layout: import("./api.ts").Layout = {
  cards: {},
  groups: [{ id: "g-hq", name: "hq", x: 24, y: 24, w: 680, h: 420 }],
};

function demoMove(target: string, list?: string, before?: string) {
      const lines = notes["to do.md"]!.split("\n");
      const find = (t: string) => (t.startsWith("^") ? lines.findIndex((l) => l.trimEnd().endsWith(` ${t}`)) : Number(t) - 1);
      const i = find(target);
      if (i < 0) throw new Error("no such todo");
      let e = i + 1;
      while (e < lines.length && lines[e]!.trim() && /^\s+/.test(lines[e]!)) e++;
      const anchor = before ? find(before) : -1;
      const block = lines.splice(i, e - i).map((l, k) => (k === 0 ? l.trimStart() : l));
      let at: number;
      if (before) {
        at = anchor > i ? anchor - (e - i) : anchor;
      } else {
        const h = lines.findIndex((l) => l === `## ${list}`);
        if (h < 0) throw new Error("no such list");
        at = h + 1;
        while (at < lines.length && !lines[at]!.startsWith("## ")) at++;
        while (at > h + 1 && !lines[at - 1]!.trim()) at--;
      }
      lines.splice(at, 0, ...block);
      notes["to do.md"] = lines.join("\n");
}

const JOB_MOVES: Record<string, string[]> = {
  new: ["saved", "filling", "applied", "skipped"],
  saved: ["new", "filling", "applied", "skipped"],
  filling: ["review", "fill_failed"],
  fill_failed: ["filling", "saved", "applied", "skipped"],
  review: ["filling", "saved", "applied", "skipped"],
  applied: ["assessment", "interviewing", "offer", "rejected", "withdrawn"],
  assessment: ["interviewing", "offer", "rejected", "withdrawn"],
  interviewing: ["offer", "rejected", "withdrawn"],
  offer: ["accepted", "declined"],
  skipped: ["new", "saved"],
};
function demoJob(id: number, company: string, title: string, location: string, stage: string, hoursAgo: number, url?: string): Job {
  const at = new Date(Date.now() - hoursAgo * 3600_000).toISOString();
  const ats = /lever/.test(url ?? "") ? "lever" : /ashby/.test(url ?? "") ? "ashby" : /workday/.test(url ?? "") ? "workday" : "greenhouse";
  return { id, url: url ?? `https://job-boards.greenhouse.io/${company.toLowerCase().replace(/\W/g, "")}/jobs/${id}`, company, title, location, ats, source: "simplify", posted_at: at, found_at: at, stage, stage_at: at, applied_at: stage === "applied" || stage === "interviewing" ? at : null, notes: "", starred: false, tab: "", fill_report: "", fill_error: "" };
}
const demoReport = {
  at: new Date().toISOString(), url: "https://jobs.lever.co/stripe/123/apply", classifier: "jev", steps: ["opened the form", "found 14 fields"], filled: 11, check: 1, needs: 2,
  rows: [
    { label: "Full name", required: true, status: "filled", key: "Full name", value: "Alex Kim", confidence: 0.99, reason: "" },
    { label: "Email", required: true, status: "filled", key: "Email", value: "alex@example.com", confidence: 0.99, reason: "" },
    { label: "Resume/CV", required: true, status: "filled", key: "Resume", value: "resume.pdf", confidence: 1, reason: "" },
    { label: "Expected graduation", required: true, status: "uncertain", key: "Graduation date", value: "April 2029", confidence: 0.62, reason: "" },
    { label: "Why Stripe?", required: true, status: "skip", key: "", value: "", confidence: null, reason: "unrecognized field" },
    { label: "Anything else we should know?", required: true, status: "skip", key: "", value: "", confidence: null, reason: "unrecognized field" },
  ],
};
let demoJobs: Job[] = [
  { ...demoJob(12, "Stripe", "Software Engineer Intern, Summer 2027", "San Francisco, CA", "review", 3, "https://jobs.lever.co/stripe/123"), tab: "t1", fill_report: JSON.stringify(demoReport), starred: true },
  demoJob(11, "Jane Street", "Software Engineer Intern", "New York, NY", "new", 1),
  demoJob(10, "Ramp", "Software Engineer Intern", "New York, NY", "new", 5, "https://jobs.ashbyhq.com/ramp/abc"),
  demoJob(9, "Nvidia", "Performance Engineering Intern", "Santa Clara, CA", "saved", 20, "https://nvidia.wd5.myworkdayjobs.com/External/job/1"),
  { ...demoJob(8, "Figma", "Software Engineer Intern", "San Francisco, CA", "fill_failed", 30), fill_error: "Workday sent a verification email; verify it, then fill again", tab: "t-closed" },
  demoJob(7, "Databricks", "Software Engineering Intern", "San Francisco, CA", "applied", 70),
  demoJob(6, "Shopify", "Software Engineer Intern", "Remote", "interviewing", 200),
  demoJob(5, "Meta", "Production Engineering Intern", "Menlo Park, CA", "rejected", 400),
  demoJob(4, "Palantir", "Software Engineer Intern", "New York, NY", "skipped", 90, "https://jobs.lever.co/palantir/1"),
];
const jobHistory: Record<number, JobMove[]> = {
  12: [{ from: "new", to: "filling", note: "", at: new Date(Date.now() - 3600_000).toISOString() }, { from: "filling", to: "review", note: "filled 11, 1 to check, 2 need you", at: new Date(Date.now() - 3500_000).toISOString() }],
};
let demoProfile: JobProfile = {
  profile: { first_name: "Alex", last_name: "Kim", email: "alex@example.com", school: "State University", degree: "Bachelor of Science", major: "Computer Science", graduation_year: "2029" },
  customAnswers: [{ question: "How did you hear about us?", answer: "LinkedIn" }],
  workAuth: [{ country: "Canada", sponsorship: "No" }],
  files: { resume: { name: "resume.pdf", type: "application/pdf", size: 98213 } },
  settings: {},
};

let demoTabs: BrowserTab[] = [
  { id: "t1", url: "https://jobs.lever.co/stripe/123/apply", title: "Stripe - Software Engineer Intern, Summer 2027", type: "page", holder: { by: "job:12", label: "Ready to review: Stripe", since: new Date().toISOString() }, yours: true },
  { id: "t2", url: "https://courses.example.edu/d2l/home", title: "Homepage - State University", type: "page" },
  { id: "t3", url: "about:blank", title: "about:blank", type: "page" },
];
export const demoInputs: TabInput[] = [];
const demoLive: Record<string, unknown>[] = [];
(globalThis as { demoLive?: Record<string, unknown>[] }).demoLive = demoLive;
(globalThis as { demoInputs?: TabInput[] }).demoInputs = demoInputs;
/** A stand-in screenshot of a page: its title and a form. */
function demoFrame(title: string) {
  const c = document.createElement("canvas");
  c.width = 1120;
  c.height = 780;
  const g = c.getContext("2d")!;
  g.fillStyle = "#fff";
  g.fillRect(0, 0, c.width, c.height);
  g.fillStyle = "#111";
  g.font = "600 28px -apple-system, sans-serif";
  g.fillText(title, 48, 72);
  g.font = "16px -apple-system, sans-serif";
  ["First name", "Last name", "Email", "Phone", "Resume"].forEach((l, i) => {
    g.fillStyle = "#555";
    g.fillText(l, 48, 140 + i * 90);
    g.strokeStyle = "#ccc";
    g.strokeRect(48, 152 + i * 90, 520, 40);
  });
  return c.toDataURL("image/jpeg", 0.8).split(",")[1];
}

const demoSettings: Setting[] = [
  { key: "workers.max_concurrent", label: "Workers at once", type: "number", value: 3, default: 3, min: 1, max: 8, overridden: false, description: "How many background workers may run at once" },
  { key: "durable.agents", label: "Agents offered", type: "string[]", value: ["claude", "opencode"], default: ["claude", "opencode"], choices: ["claude", "codex", "opencode"], overridden: false, description: "Coding agents new durable tasks can use; the others stay installed but aren't offered" },
  { key: "durable.agent", label: "Default agent", type: "string", value: "claude", default: "claude", choices: ["claude", "codex", "opencode"], overridden: false, description: "Coding agent for durable tasks that don't name one; the first offered agent when this one is off" },
  { key: "durable.model.claude", label: "Claude model", type: "string", value: "", default: "", overridden: false, description: "Model for Claude Code tasks (blank: Claude Code's default)" },
  { key: "durable.model.codex", label: "Codex model", type: "string", value: "", default: "", overridden: false, description: "Model for Codex tasks, e.g. gpt-5.6-luna (blank: Codex's default)" },
  { key: "durable.model.opencode", label: "OpenCode model", type: "string", value: "", default: "", overridden: false, description: "Model for OpenCode tasks as provider/model (blank: OpenCode's default)" },
  { key: "thread.idle_minutes", label: "Conversation reset after", type: "number", value: 60, default: 60, min: 5, max: 1440, overridden: false, description: "Minutes of silence before a conversation resets on its own" },
  { key: "memory.recall_max", label: "Facts per turn", type: "number", value: 5, default: 5, min: 0, max: 20, overridden: false, description: "Max remembered facts injected per turn (0 disables recall)" },
  { key: "brief.enabled", label: "Morning brief", type: "boolean", value: true, default: true, overridden: false, description: "Post the 8am brief (today's events, deadlines, mail needing action)" },
  { key: "email.urgent_interrupt", label: "Urgent email right away", type: "boolean", value: true, default: true, overridden: false, description: "Post right away when an email needs action now (else it waits for the morning brief)" },
  { key: "d2l.courses", label: "D2L courses", type: "string[]", value: ["CS 301", "STAT 210"], default: [], overridden: true, description: "D2L course name prefixes to monitor, e.g. CS 301" },
  { key: "swejobs.enabled", label: "Internship alerts", type: "boolean", value: true, default: true, overridden: false, description: "Watch company boards for new SWE/quant internships every minute" },
  { key: "notify.room", label: "Notification room", type: "string", value: "", default: "", overridden: false, description: "Matrix room id where recipes post (defaults to the owner DM)" },
  { key: "sites.logins", label: "Site logins", type: "string[]", value: ["university|portal.example.edu|…"], default: [], overridden: false, description: "Sites neo can log into itself" },
];

export function demoClient(): Api {
  return {
    tasks: async () => [...tasks],
    task: async (id) => ({
      ...tasks.find((t) => t.id === id)!,
      events: [
        { id: 1, ts: iso(13), kind: "status", text: "running" },
        { id: 2, ts: iso(12), kind: "progress", text: "Claude is working" },
      ],
    }),
    // Task 71's reply grows a few words a second, as Claude streams it.
    draft: async (id) => ({
      text:
        id === 71
          ? "The etag test fails because the mock clock starts at zero, so the first retry lands before the cache entry exists. "
              .repeat(4)
              .split(" ")
              .slice(0, 8 + ((Date.now() / 250) % 60))
              .join(" ")
          : "",
    }),
    transcript: async (id) =>
      id === 71
        ? transcript
        : id === 72
          ? [
              { ts: iso(1), role: "user", kind: "text", text: "when is the stats midterm and what does it cover" },
              {
                ts: iso(1),
                role: "assistant",
                kind: "tool",
                text: 'fetch_page {"url":"https://courses.example.edu/d2l/api/le/1.7/123/content/toc"}',
              },
              { ts: iso(1), role: "user", kind: "result", text: '{"Modules":[{"Title":"Course outline"}]}' },
            ]
          : (chats[id] ?? []),
    screen: async (_id, pane) => ({ screen: pane === 0 ? screen : pane === 1 ? "ubuntu@devbox:~/work/hq$ " : "" }),
    create: async (b) => {
      const t: Task = {
        ...tasks[2]!,
        id: Math.max(...tasks.map((x) => x.id)) + 1,
        goal: b.goal,
        title: null,
        status: b.backlog ? "backlog" : "queued",
        kind: b.backlog || b.repo ? "durable" : ((b.kind as Task["kind"]) ?? "durable"),
        host: (b.host as Task["host"]) ?? "ec2",
        agent: b.agent ?? "claude",
        agent_name: b.agent === "codex" ? "Codex" : b.agent === "opencode" ? "OpenCode" : "Claude",
        repo: b.repo ?? null,
        cwd: b.cwd ?? null,
        main_checkout: b.main_checkout ? 1 : 0,
        window: null,
        attach: b.backlog ? null : base.attach,
        created_at: new Date().toISOString(),
        started_at: null,
        finished_at: null,
        result: null,
        pr: null,
        hidden: 0,
      };
      tasks.unshift(t);
      return t;
    },
    startTask: async (id) => {
      const t = tasks.find((x) => x.id === id);
      if (!t || t.status !== "backlog") throw new Error("only backlog tasks can be started");
      t.status = "queued";
      return t;
    },
    editTask: async (id, b) => {
      const t = tasks.find((x) => x.id === id);
      if (!t || t.status !== "backlog") throw new Error("only backlog tasks can be edited");
      if (b.goal !== undefined) {
        t.goal = b.goal;
        t.title = null;
      }
      if (b.host !== undefined) t.host = (b.host || "ec2") as Task["host"];
      if (b.agent !== undefined) t.agent = b.agent || "claude";
      if (b.repo !== undefined) t.repo = b.repo || null;
      return t;
    },
    deleteTask: async (id) => {
      const i = tasks.findIndex((x) => x.id === id && x.status === "backlog");
      if (i < 0) throw new Error("only backlog tasks can be deleted");
      tasks.splice(i, 1);
      return { ok: true };
    },
    removeWorktree: async (id) => {
      const t = tasks.find((x) => x.id === id);
      if (t) t.worktree_state = "removed";
      return { message: `removed worktree for task #${id}` };
    },
    projects: async () => demoProjects.map((p) => ({ ...p })),
    syncProjects: async () => demoProjects.map((p) => ({ ...p })),
    createProject: async (b) => {
      const p: Project = {
        full_name: `alexk/${b.name}`,
        owner: "alexk",
        name: b.name,
        description: b.description ?? "",
        homepage: "",
        default_branch: "main",
        private: b.private ?? true,
        archived: false,
        fork: false,
        pushed_at: new Date().toISOString(),
        ci_status: "",
        open_prs: [],
        hosts: [],
        pinned: b.pinned ?? true,
        default_host: (b.default_host as Project["default_host"]) ?? "",
        default_agent: "",
        synced_at: new Date().toISOString(),
      };
      demoProjects = [p, ...demoProjects];
      let task: Task | undefined;
      if (b.goal) {
        task = {
          ...base,
          id: Math.max(...tasks.map((x) => x.id)) + 1,
          goal: b.goal,
          kind: "durable",
          host: (b.host as Task["host"]) ?? "ec2",
          repo: p.full_name,
          status: b.backlog ? "backlog" : "queued",
          window: null,
          created_at: new Date().toISOString(),
          started_at: null,
        };
        tasks.unshift(task);
      }
      return { project: p, task };
    },
    updateProject: async (fullName, b) => {
      const p = demoProjects.find((x) => x.full_name === fullName);
      if (!p) throw new Error("project not found");
      if (b.pinned !== undefined) p.pinned = b.pinned;
      if (b.default_host !== undefined) p.default_host = b.default_host as Project["default_host"];
      if (b.default_agent !== undefined) p.default_agent = b.default_agent;
      return { ...p };
    },
    refreshProject: async (fullName) => {
      const p = demoProjects.find((x) => x.full_name === fullName);
      if (!p) throw new Error("project not found");
      return { ...p };
    },
    mergePR: async (fullName, num) => {
      const p = demoProjects.find((x) => x.full_name === fullName);
      if (p) p.open_prs = p.open_prs.filter((x) => x.number !== num);
      return { ok: true, project: p };
    },
    closePR: async (fullName, num) => {
      const p = demoProjects.find((x) => x.full_name === fullName);
      if (p) p.open_prs = p.open_prs.filter((x) => x.number !== num);
      return { ok: true, project: p };
    },
    agents: async () => {
      const on = demoSettings.find((x) => x.key === "durable.agents")!.value as string[];
      const def = demoSettings.find((x) => x.key === "durable.agent")!.value as string;
      const names: Record<string, string> = { claude: "Claude", codex: "Codex", opencode: "OpenCode" };
      return on.map((id) => ({ id, name: names[id], default: id === (on.includes(def) ? def : on[0]) }));
    },
    settings: async () => demoSettings.map((x) => ({ ...x })),
    jobs: async () => ({ jobs: demoJobs.map((j) => ({ ...j })), stages: Object.keys(JOB_MOVES), moves: JOB_MOVES }),
    job: async (id: number) => ({ job: { ...demoJobs.find((j) => j.id === id)! }, history: jobHistory[id] ?? [] }),
    addJob: async (b: { url: string; title?: string }) => {
      const had = demoJobs.find((j) => j.url === b.url);
      if (had) return { job: had, new: false };
      const host = new URL(b.url).pathname.split("/")[1] || new URL(b.url).hostname;
      const j = demoJob(Math.max(...demoJobs.map((x) => x.id)) + 1, host[0].toUpperCase() + host.slice(1), b.title || "Untitled role", "", "saved", 0, b.url);
      j.source = "manual";
      demoJobs.unshift(j);
      return { job: j, new: true };
    },
    editJob: async (id: number, e: Partial<Job>) => ({ job: Object.assign(demoJobs.find((j) => j.id === id)!, e) }),
    moveJob: async (id: number, stage: string) => {
      const j = demoJobs.find((x) => x.id === id)!;
      if (!(JOB_MOVES[j.stage] ?? []).includes(stage)) throw new Error(`can't go from ${j.stage} to ${stage}`);
      (jobHistory[id] ??= []).push({ from: j.stage, to: stage, note: "", at: new Date().toISOString() });
      j.stage = stage;
      if (stage === "applied") j.applied_at = new Date().toISOString();
      return { job: { ...j } };
    },
    fillJob: async (id: number) => {
      const j = demoJobs.find((x) => x.id === id)!;
      if (!(JOB_MOVES[j.stage] ?? []).includes("filling")) throw new Error(`can't go from ${j.stage} to filling`);
      j.stage = "filling";
      setTimeout(() => {
        j.stage = "review";
        j.tab = "t1";
        j.fill_report = JSON.stringify(demoReport);
      }, 1200);
      return { job: { ...j } };
    },
    jobProfile: async () => ({ profile: structuredClone(demoProfile), accounts: [{ host: "nvidia.wd5.myworkdayjobs.com", email: "alex@example.com", password: "Xq7!kP2m#Rt9wLz4", created_at: new Date().toISOString() }] }),
    saveJobProfile: async (p: JobProfile) => {
      demoProfile = { ...p, files: Object.fromEntries(Object.entries(p.files).map(([k, f]) => [k, { name: f.name, type: f.type, size: f.data ? f.data.length : f.size }])) };
      return { profile: structuredClone(demoProfile) };
    },
    termConn: (_task: number, pane: number) => {
      let on: (m: TermIn) => void = () => {};
      let text = (pane === 0 ? screen : pane === 1 ? "ubuntu@devbox:~/work/hq$ " : "").replace(/\n/g, "\r\n");
      return {
        send: (m: { t: string; data?: string }) => {
          if (m.t !== "input" || !m.data) return;
          const out = m.data === "\r" ? "\r\n" : m.data;
          text += out;
          on({ t: "out", data: new TextEncoder().encode(out) });
        },
        close: () => {},
        onMessage: (fn: (m: TermIn) => void) => {
          on = fn;
          setTimeout(() => fn({ t: "screen", vt: text }));
        },
        onState: (fn: (open: boolean) => void) => setTimeout(() => fn(true)),
      };
    },
    liveTab: (id: string) => {
      let on: (m: LiveIn) => void = () => {};
      const t = demoTabs.find((x) => x.id === id);
      return {
        send: (m: Record<string, unknown>) => {
          demoLive.push(m);
          if (m.t === "view") on({ t: "frame", data: demoFrame(t?.title ?? ""), w: Number(m.w), h: Number(m.h) });
          else if (t) t.holder = { by: "hanz", since: new Date().toISOString() };
          if (m.t === "copy") on({ t: "copied", text: "selected text" });
        },
        close: () => {},
        onMessage: (fn: (m: LiveIn) => void) => {
          on = fn;
          setTimeout(() => fn({ t: "nav", url: t?.url ?? "", title: t?.title ?? "", back: true, forward: false }));
        },
        onState: (fn: (open: boolean) => void) => setTimeout(() => fn(true)),
      };
    },
    readerEntries: async (f: ReaderFilter) => {
      const entries = demoEntries.filter((e) => (f === "unread" ? e.status === "unread" : f === "starred" ? e.starred : true)).map((e) => ({ ...e }));
      return { total: entries.length, entries };
    },
    readerMark: async (ids: number[], status: "read" | "unread") => ((demoEntries = demoEntries.map((e) => (ids.includes(e.id) ? { ...e, status } : e))), {}),
    readerStar: async (id: number) => ((demoEntries = demoEntries.map((e) => (e.id === id ? { ...e, starred: !e.starred } : e))), {}),
    readerFetch: async (e: ReaderEntry) => {
      const content = `${para}${para}`;
      demoEntries = demoEntries.map((d) => (d.id === e.id ? { ...d, content } : d));
      return content;
    },
    readerFeeds: async () => demoFeeds.map((f) => ({ ...f })),
    readerCounts: async () => ({ unreads: Object.fromEntries(demoFeeds.map((f) => [f.id, demoEntries.filter((e) => e.feed.id === f.id && e.status === "unread").length])) }),
    readerAdd: async (url: string) => {
      const id = demoFeeds.length + 1;
      demoFeeds.push({ id, title: new URL(url.includes("://") ? url : `https://${url}`).host, site_url: url, feed_url: url, parsing_error_count: 0, parsing_error_message: "" });
      return { feed_id: id };
    },
    readerRemove: async (id: number) => (demoFeeds.splice(demoFeeds.findIndex((f) => f.id === id), 1), {}),
    readerRefresh: async () => ({}),
    readerImport: async () => {},
    browserTabs: async () => demoTabs.map((t) => ({ ...t })),
    nekoLogin: async () => {
      throw new Error("The browser stream only runs against the server");
    },
    activateTab: async () => ({ ok: true }),
    openTab: async (url: string) => {
      const t = { id: `t${demoTabs.length + 1}`, url: url || "about:blank", title: url || "New tab", type: "page", holder: { by: "hanz", since: new Date().toISOString() }, yours: true };
      demoTabs.push(t);
      return t;
    },
    closeTab: async (id: string) => ((demoTabs = demoTabs.filter((t) => t.id !== id)), { ok: true }),
    releaseTab: async (id: string) => {
      const t = demoTabs.find((x) => x.id === id);
      if (t?.holder?.by === "hanz") delete t.holder;
      return { ok: true };
    },
    tabInput: async (id: string, input: TabInput) => {
      const t = demoTabs.find((x) => x.id === id);
      if (t) t.holder = { by: "hanz", since: new Date().toISOString() };
      demoInputs.push(input);
      return { ok: true };
    },
    watchTab: async (id: string, on: (m: TabMessage) => void, signal: AbortSignal) => {
      const t = demoTabs.find((x) => x.id === id);
      on({ type: "frame", data: demoFrame(t?.title ?? ""), w: 1120, h: 780 });
      await new Promise<void>((r) => signal.addEventListener("abort", () => r()));
    },
    openLogin: async (host: string) => ({ command: host === "mac" ? "claude /login" : `ssh -t devbox 'bash -lc "claude /login"'` }),
    setSetting: async (key: string, value: unknown) => {
      const x = demoSettings.find((s) => s.key === key);
      if (!x) throw new Error("unknown setting");
      if (Array.isArray(value) && x.choices && !value.length) throw new Error(`${key} needs at least one`);
      Object.assign(x, { value, overridden: true });
      return { key, value };
    },
    resetSetting: async (key: string) => {
      const x = demoSettings.find((s) => s.key === key)!;
      Object.assign(x, { value: x.default, overridden: false });
      return { key, value: x.default };
    },
    message: () => ok("sent to Claude in task #71"),
    shell: () => ok("running in the shell."),
    keys: (_id: number, _pane: number, keys: string[]) => ok(`sent ${keys.join(" ")}.`),
    dev: () => ok("dev server started."),
    stop: () => ok("interrupted."),
    close: () => ok("closed."),
    channels: async () => [
      { id: "!demo", name: "neo", kind: "main", muted: false, busy: false, last: { role: "assistant", text: "Two things: #71 Claude is adding the usage panel…", ts: iso(2) } },
      { id: "!jobs", name: "SWE jobs", kind: "swejobs", muted: false, busy: true, last: { role: "system", text: "[recipe:swejobs] 🚨 **Cloudflare** — Software Engineer Intern (2027)", ts: iso(14) } },
      { id: "!inbox", name: "Inbox", kind: "inbox", muted: true, busy: false, last: { role: "system", text: "📬 **needs you now** — Offer deadline extended", ts: iso(60 * 26) } },
      { id: "!school", name: "School", kind: "school", muted: false, busy: false, last: null },
    ],
    mute: async () => ({ ok: true }),
    chat: async (room) =>
      room && room !== "!demo"
        ? {
            room,
            busy: room === "!jobs",
            turns:
              room === "!jobs"
                ? [
                    { id: 11, role: "system" as const, text: "[recipe:swejobs] 🚨 **Tenstorrent** — AI SW Intern, Infrastructure\nAustin, TX · posted 4m ago", ts: iso(90) },
                    { id: 12, role: "system" as const, text: "[recipe:swejobs] 🚨 **Cloudflare** — Software Engineer Intern (2027)\nIn-Office · posted 1m ago", ts: iso(14) },
                    { id: 13, role: "user" as const, text: "skip tenstorrent from now on", ts: iso(3) },
                  ]
                : room === "!inbox"
                  ? [{ id: 21, role: "system" as const, text: "📬 **needs you now** — Offer deadline extended\nfrom recruiting@example.com", ts: iso(60 * 26) }]
                  : [],
          }
        : {
      room: "!demo",
      busy: false,
      turns: [
        { id: 1, role: "user", text: "can you check on the CI pipeline for my portfolio site", ts: iso(20) },
        { id: 2, role: "assistant", text: "Started a Claude task on the Mac for it (#64). I'll tell you what it finds.", ts: iso(20) },
        { id: 3, role: "user", text: "whats running right now?", ts: iso(2), images: ["demo.svg"] },
        {
          id: 4,
          role: "assistant",
          text: "Two things:\n\n- **#71** Claude is adding the usage panel to the board.\n- **#72** a quick job is looking up the stats midterm.\n\n#70 is waiting on you about the job scraper backoff.",
          ts: iso(2),
        },
      ],
    },
    say: async () => ({ ok: true }),
    media: async () =>
      new Blob(
        ['<svg xmlns="http://www.w3.org/2000/svg" width="480" height="300"><rect width="480" height="300" fill="#45403a"/><circle cx="360" cy="90" r="40" fill="#d8a657"/><path d="M0 300 L160 140 L280 260 L360 190 L480 300Z" fill="#7daea3"/></svg>'],
        { type: "image/svg+xml" },
      ),
    pairDevice: async () => ({ id: 1, token: "dev_demo" }),
    logins: async () => demoLogins(),
    loginShot: async () => loginShot(live.phase === "done"),
    startLogin: async () => ({ started: true }),
    checkLogin: async (site) => sites.find((s) => s.site === site)!,
    enterCode: async () => {
      codeAt = Date.now();
      live.phase = "verifying";
      live.steps.push({ at: Date.now() / 1000, text: "Entered the passcode" });
      return { ok: true };
    },
    hide: async () => ({ ok: true }),
    hideFinished: async () => ({ hidden: 2 }),
    notes: async () =>
      Object.entries(notes)
        .map(([path, text]) => ({ path, title: path.split("/").pop()!.replace(/\.md$/, ""), mtime: now - path.length * 3600_000, size: text.length }))
        .sort((a, b) => a.path.localeCompare(b.path)),
    note: async (path) => {
      if (!(path in notes)) throw new Error("no such note");
      return { path, text: notes[path]!, version: String(notes[path]!.length), mtime: now };
    },
    saveNote: async (path, _base, version, text) => {
      if (!version && path in notes) throw new Error(`${path} already exists`);
      notes[path] = text;
      return { path, text, version: String(text.length), mtime: Date.now(), merged: false };
    },
    moveNote: async (from, to) => {
      for (const p of Object.keys(notes)) {
        if (p !== from && !p.startsWith(`${from}/`)) continue;
        notes[to + p.slice(from.length)] = notes[p]!;
        delete notes[p];
      }
      return { path: to };
    },
    deleteNote: async (path) => {
      delete notes[path];
      return { ok: true };
    },
    searchNotes: async (q) => {
      const words = q.toLowerCase().split(/\s+/).filter(Boolean);
      const out: import("./api.ts").Hit[] = [];
      for (const [path, text] of Object.entries(notes)) {
        if (words.every((w) => path.toLowerCase().includes(w))) out.push({ path, line: 0, text: "" });
        text.split("\n").forEach((l, i) => {
          if (l.trim() && words.every((w) => `${path} ${l}`.toLowerCase().includes(w)) && !words.every((w) => path.toLowerCase().includes(w)))
            out.push({ path, line: i + 1, text: l.trim() });
        });
      }
      return out.slice(0, 50);
    },
    backlinks: async (path) => {
      const name = path.split("/").pop()!.replace(/\.md$/, "").toLowerCase();
      const out: import("./api.ts").Hit[] = [];
      for (const [p, text] of Object.entries(notes)) {
        if (p === path) continue;
        text.split("\n").forEach((l, i) => l.toLowerCase().includes(`[[${name}`) && out.push({ path: p, line: i + 1, text: l.trim() }));
      }
      return out;
    },
    todos: async () => ({
      path: "to do.md",
      version: String(notes["to do.md"]!.length),
      items: demoTodos(),
      headings: notes["to do.md"]!.split("\n").filter((l) => l.startsWith("## ")).map((l) => l.slice(3)),
    }),
    addTodo: async (text, under, fields) => {
      if (fields?.due) text = `${text} [due:: ${fields.due}]`;
      const lines = notes["to do.md"]!.split("\n");
      const h = lines.findIndex((l) => l.replace(/^#+\s*/, "") === (under ?? "now"));
      let at = h + 1;
      while (at < lines.length && lines[at]!.startsWith("- ")) at++;
      lines.splice(at, 0, `- [ ] ${text}`);
      notes["to do.md"] = lines.join("\n");
      return demoTodos().find((t) => text.startsWith(t.text))!;
    },
    editTodo: async (target, e) => {
      const items = demoTodos();
      const t = items.find((x) => (x.id && `^${x.id}` === target) || String(x.line) === target);
      if (!t) throw new Error("no such todo");
      const lines = notes["to do.md"]!.split("\n");
      let l = lines[t.line - 1]!;
      if (e.delete) {
        lines.splice(t.line - 1, 1);
        notes["to do.md"] = lines.join("\n");
        return { ok: true as const };
      }
      if (e.move_under) {
        if (!lines.includes(`## ${e.move_under}`)) notes["to do.md"] = `${notes["to do.md"]!.replace(/\n*$/, "")}\n\n## ${e.move_under}\n`;
        demoMove(target, e.move_under);
        return demoTodos().find((x) => x.text === t.text)!;
      }
      if (e.tick) l = l.replace("- [ ]", "- [x]");
      if (e.untick) l = l.replace("- [x]", "- [ ]");
      if (e.text !== undefined) l = l.replace(t.text, e.text);
      for (const [k, v] of Object.entries(e.fields ?? {})) {
        l = l.replace(new RegExp(`\\s*\\[${k}:: [^\\]]*\\]`), "");
        if (v) l = l.replace(/(\s\^[a-z0-9-]+)?$/, (m) => ` [${k}:: ${v}]${m}`);
      }
      lines[t.line - 1] = l;
      notes["to do.md"] = lines.join("\n");
      return demoTodos().find((x) => x.line === t.line)!;
    },
    runTodo: async (target) => {
      const t = demoTodos().find((x) => (x.id && `^${x.id}` === target) || String(x.line) === target)!;
      const task = { ...tasks[2]!, id: 90 + t.line, goal: t.text, title: t.text, status: "queued" as const };
      tasks.unshift(task);
      const lines = notes["to do.md"]!.split("\n");
      lines[t.line - 1] = `${lines[t.line - 1]} [agent:: ${task.id}]`;
      notes["to do.md"] = lines.join("\n");
      return { task, todo: demoTodos().find((x) => x.line === t.line)! };
    },
    moveTodo: async (target, b) => {
      demoMove(target, b.list, b.before);
      return { ok: true as const };
    },
    lists: async (b) => {
      const lines = notes["to do.md"]!.split("\n");
      const range = (name: string) => {
        const h = lines.findIndex((l) => l === `## ${name}`);
        let e = h + 1;
        while (e < lines.length && !lines[e]!.startsWith("## ")) e++;
        return [h, e] as const;
      };
      if (b.op === "add") lines.push("", `## ${b.name}`, "");
      if (b.op === "rename") lines[range(b.name)[0]] = `## ${b.to}`;
      if (b.op === "delete") {
        const [h, e] = range(b.name);
        lines.splice(h, e - h);
      }
      if (b.op === "move") {
        const [h, e] = range(b.name);
        const cut = lines.splice(h, e - h);
        const at = b.before ? range(b.before)[0] : lines.length;
        lines.splice(at, 0, ...cut);
      }
      notes["to do.md"] = lines.join("\n");
      return { headings: lines.filter((l) => l.startsWith("## ")).map((l) => l.slice(3)) };
    },
    archiveMail: async () => ({ dismissed: true, archived: true }),
    canvas: async () => layout,
    saveCanvas: async (l) => (layout = l),
    today: async () => ({
      deadlines: [
        { course: "Algorithms", kind: "assignment", title: "Assignment 4", due: new Date(now + 2 * 86400_000 + 3600_000).toISOString(), url: "" },
        { course: "Statistics", kind: "quiz", title: "Quiz 5", due: new Date(now + 5 * 86400_000).toISOString(), url: "" },
      ],
      events: [
        { id: "e1", summary: "Algorithms lecture", start: new Date(now + 2 * 3600_000).toISOString(), end: new Date(now + 3.3 * 3600_000).toISOString(), allDay: false, location: "Room 101", link: "" },
        { id: "e2", summary: "Gym", start: new Date(now + 6 * 3600_000).toISOString(), end: new Date(now + 7 * 3600_000).toISOString(), allDay: false, location: "", link: "" },
        { id: "e3", summary: "Study group", start: new Date(now + 26 * 3600_000).toISOString(), end: new Date(now + 28 * 3600_000).toISOString(), allDay: false, location: "Library", link: "" },
      ],
      inbox: [{ id: "m1", from: "recruiting@example.com", subject: "Offer deadline extended to Friday", snippet: "We can give you until Friday to decide.", received: iso(90) }],
      todos: demoTodos().filter((t) => !t.done && (t.fields.due || t.heading.at(-1) === "now")),
      waiting: tasks.filter((t) => t.status === "blocked" || t.status === "awaiting"),
      name: "Alex",
      can_archive: false,
    }),
    stream: (on, signal) =>
      new Promise<void>((resolve) => {
        on({ type: "hello" });
        const lines = ["Reading apps/agent/internal/daemon/board.go", "Running go test ./internal/usage", "Editing apps/board/src/UsageCard.tsx", "3 tests passed"];
        let i = 0;
        const t = setInterval(() => on({ type: "line", id: 71, line: lines[i++ % lines.length]! }), 2500);
        signal.addEventListener("abort", () => (clearInterval(t), resolve()));
      }),
    usage: async () => ({
      claude: {
        five_hour: { used_percentage: 34, resets_at: now / 1000 + 7200, window_minutes: 300 },
        seven_day: { used_percentage: 81, resets_at: now / 1000 + 86400 * 3, window_minutes: 10080 },
        at: iso(2),
      },
      codex: {
        primary: { used_percentage: 12, resets_at: now / 1000 + 86400 * 20, window_minutes: 43200 },
        at: iso(40),
      },
      go: {
        rolling: { percent: 8, resetsAt: new Date(now + 3 * 3600_000).toISOString() },
        weekly: { percent: 22, resetsAt: new Date(now + 4 * 86400_000).toISOString() },
        monthly: { percent: 9, resetsAt: new Date(now + 25 * 86400_000).toISOString() },
      },
    }),
  };
}
