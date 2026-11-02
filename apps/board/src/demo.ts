// Development only (`vite` with ?demo): a fake API with sample tasks, so the board can
// be looked at without signing in or reaching the tailnet. Never bundled in production.
import type { Api, LiveLogin, Logins, SiteLogin, Task, TranscriptEntry } from "./api.ts";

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
  attach: 'rex do session.select session_id="$(rex -S neopoke session inspect neopoke-agent --json | jq -r .session_id)" window_id=window:01a0003',
};

const tasks: Task[] = [
  {
    ...base,
    id: 71,
    title: "Usage panel for the agents board",
    summary: "Claude 5-hour and weekly limits plus Go spend, on the board",
    kind: "durable",
    host: "ec2",
    status: "running",
    goal: "add a usage panel to the agents board: claude 5-hour and weekly limits from the status line, go spend from pi's usage",
    cwd: "/home/ubuntu/projects/neopoke",
    progress: "Claude is working",
    pr: { url: "https://github.com/hanzpo/neopoke/pull/14", repo: "hanzpo/neopoke", number: 14, title: "Usage panel on the board", state: "draft", checks: "pending", branch: "usage-panel" },
    created_at: iso(14),
    started_at: iso(13),
  },
  {
    ...base,
    id: 70,
    title: "Deterministic swejobs retry backoff",
    agent: "codex",
    agent_name: "Codex",
    kind: "durable",
    host: "mac",
    status: "blocked",
    goal: "fix the flaky swejobs etag test and make the retry backoff deterministic",
    cwd: "~/projects/neopoke",
    progress:
      "waiting on Hanz: should the 429 backoff reset after a success, or only after an hour of quiet? the current test assumes the first.",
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
    result: "The production build succeeds and the README lists each concept with its file. Opened a PR on github.com/hanzpo/react-basics.",
    pr: { url: "https://github.com/hanzpo/react-basics/pull/1", repo: "hanzpo/react-basics", number: 1, title: "React basics showcase", state: "open", checks: "passing", branch: "basics" },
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
    goal: "port the econ371 study site's practice sets to the stat 231 site",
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
    title: "STAT 231 midterm date and coverage",
    kind: "ephemeral",
    agent: null,
    agent_name: undefined,
    host: null,
    status: "running",
    goal: "when is the stat 231 midterm and what does it cover",
    window: null,
    attach: null,
    progress: "using fetch_as_hanz",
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
    goal: "summarise the email from the co-op office about interview scheduling",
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
    goal: "find the due date for econ 371 assignment 3",
    window: null,
    attach: null,
    result: "friday oct 10, 11:59pm on learn.",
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
    text: tasks[0]!.goal + "\n\nYou are durable task #71, started by neo (Hanz's assistant) from his chat.",
  },
  {
    ts: iso(13),
    role: "assistant",
    kind: "text",
    text: "I'll start by looking at how the board gets its data and where usage could come from.",
  },
  { ts: iso(13), role: "user", kind: "text", text: "the usage card should look like this", images: ["demo.svg"] },
  { ts: iso(12), role: "assistant", kind: "tool", text: 'Read {"file_path":"apps/agent/src/daemon/board.ts"}' },
  { ts: iso(12), role: "user", kind: "result", text: "// The agents board's API (agents.hanzpo.com)…" },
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
    site: "uwaterloo",
    hosts: ["uwaterloo.ca"],
    loginUrl: "https://uwaterloo.ca/final-examination-schedule/saml_login",
    doneOrigin: "https://uwaterloo.ca",
    credentialsSite: "uwaterloo",
    credentials: true,
    running: null,
    waitingForCode: false,
    pausedUntil: null,
    last: { started: iso(185), finished: iso(184), ok: true, message: "logged into uwaterloo.ca (6.1s)", asked: false },
    session: { loggedIn: true, at: iso(42), how: "check" },
  },
  {
    site: "uwaterloo-learn",
    hosts: ["learn.uwaterloo.ca", "outline.uwaterloo.ca"],
    loginUrl: "https://learn.uwaterloo.ca/d2l/login?target=%2fd2l%2fhome",
    doneOrigin: "https://learn.uwaterloo.ca",
    credentialsSite: "uwaterloo",
    credentials: true,
    running: iso(0.6),
    waitingForCode: true,
    pausedUntil: null,
    last: { started: iso(400), finished: iso(396), ok: false, message: "login to learn.uwaterloo.ca failed: timed out waiting for the Duo passcode", asked: false },
    session: { loggedIn: false, at: iso(0.7), how: "expired" },
  },
];
const live: LiveLogin = {
  site: "uwaterloo-learn",
  url: sites[1]!.loginUrl,
  running: true,
  phase: "code",
  started_at: sec(0.6),
  finished_at: null,
  ok: null,
  error: null,
  shot_at: sec(0.05),
  steps: [
    { at: sec(0.6), text: "Opening learn.uwaterloo.ca/d2l/login" },
    { at: sec(0.55), text: "On idp.uwaterloo.ca/idp/profile/SAML2/Redirect/SSO" },
    { at: sec(0.54), text: "Typed the username (hpo)" },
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
    s.last = { started: s.last!.started, finished: new Date().toISOString(), ok: true, message: "logged into learn.uwaterloo.ca (41s)", asked: true };
    if (live.running) {
      live.steps.push({ at: Date.now() / 1000, text: "Signed in, on learn.uwaterloo.ca/d2l/home" });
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
          ? `<rect width="800" height="56" fill="#1f2a44"/><text x="24" y="35" fill="#fff" font-size="18">LEARN · Home</text><rect x="24" y="84" width="752" height="120" rx="8" fill="#fff"/><text x="44" y="124" font-size="16" fill="#333">My courses</text><rect x="44" y="144" width="200" height="40" rx="4" fill="#dfe6f3"/><rect x="264" y="144" width="200" height="40" rx="4" fill="#dfe6f3"/>`
          : `<rect x="200" y="90" width="400" height="400" rx="10" fill="#fff" stroke="#dde1e6"/><text x="400" y="160" text-anchor="middle" font-size="22" fill="#222">Enter your passcode</text><text x="400" y="196" text-anchor="middle" font-size="14" fill="#666">We sent a text to ••• ••• 1234</text><rect x="250" y="236" width="300" height="48" rx="6" fill="#fff" stroke="#9aa3ad"/><rect x="250" y="310" width="300" height="46" rx="6" fill="#1a6ed8"/><text x="400" y="339" text-anchor="middle" font-size="16" fill="#fff">Verify</text><text x="400" y="410" text-anchor="middle" font-size="13" fill="#1a6ed8">Other options</text>`) +
        `</svg>`,
    ],
    { type: "image/svg+xml" },
  );

export function demoClient(): Api {
  return {
    tasks: async () => tasks,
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
              { ts: iso(1), role: "user", kind: "text", text: "when is the stat 231 midterm and what does it cover" },
              {
                ts: iso(1),
                role: "assistant",
                kind: "tool",
                text: 'fetch_as_hanz {"url":"https://learn.uwaterloo.ca/d2l/api/le/1.7/123/content/toc"}',
              },
              { ts: iso(1), role: "user", kind: "result", text: '{"Modules":[{"Title":"Course outline"}]}' },
            ]
          : [],
    screen: async (_id, pane) => ({ screen: pane === 0 ? screen : pane === 1 ? "ubuntu@neopoke:~/work/neopoke$ " : "" }),
    create: async (b) => ({ ...tasks[2]!, id: 99, goal: b.goal }),
    agents: async () => [
      { id: "claude", name: "Claude", default: true },
      { id: "codex", name: "Codex", default: false },
      { id: "opencode", name: "OpenCode", default: false },
    ],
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
                    { id: 11, role: "system" as const, text: "[recipe:swejobs] 🚨 **Tenstorrent** — AI SW Intern, Infrastructure\nToronto · posted 4m ago", ts: iso(90) },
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
        { id: 1, role: "user", text: "can you check on the CI pipeline for neopoke", ts: iso(20) },
        { id: 2, role: "assistant", text: "Started a Claude task on the Mac for it (#64). I'll tell you what it finds.", ts: iso(20) },
        { id: 3, role: "user", text: "whats running right now?", ts: iso(2), images: ["demo.svg"] },
        {
          id: 4,
          role: "assistant",
          text: "Two things:\n\n- **#71** Claude is adding the usage panel to the board.\n- **#72** a quick job is looking up the STAT 231 midterm.\n\n#70 is waiting on you about the swejobs backoff.",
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
