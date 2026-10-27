// Development only (`vite` with ?demo): a fake API with sample tasks, so the board can
// be looked at without signing in or reaching the tailnet. Never bundled in production.
import type { Api, Task, TranscriptEntry } from "./api.ts";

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
  tmux: "@3",
  terminal: null as "rex" | null,
  cwd: null,
  progress: null,
  attach: "ssh neopoke -t 'tmux attach -t neopoke-agent \\; select-window -t task-1'",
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
    created_at: iso(14),
    started_at: iso(13),
  },
  {
    ...base,
    id: 70,
    title: "Deterministic swejobs retry backoff",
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
    result: "The production build succeeds and the README lists each concept with its file. Pushed to github.com/hanzpo/react-basics.",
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
    tmux: null,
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
    tmux: null,
    error: "its tmux window is gone",
    created_at: iso(900),
    started_at: iso(890),
    finished_at: iso(600),
  },
  {
    ...base,
    id: 72,
    title: "STAT 231 midterm date and coverage",
    kind: "ephemeral",
    host: null,
    status: "running",
    goal: "when is the stat 231 midterm and what does it cover",
    tmux: null,
    attach: null,
    progress: "using fetch_as_hanz",
    created_at: iso(1),
    started_at: iso(1),
  },
  {
    ...base,
    id: 68,
    kind: "ephemeral",
    host: null,
    status: "done",
    goal: "summarise the email from the co-op office about interview scheduling",
    tmux: null,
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
    host: null,
    status: "done",
    goal: "find the due date for econ 371 assignment 3",
    tmux: null,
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
    message: () => ok("sent to claude."),
    shell: () => ok("running in the shell."),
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
    hide: async () => ({ ok: true }),
    hideFinished: async () => ({ hidden: 2 }),
    usage: async () => ({
      claude: {
        five_hour: { used_percentage: 34, resets_at: now / 1000 + 7200 },
        seven_day: { used_percentage: 81, resets_at: now / 1000 + 86400 * 3 },
        at: iso(2),
      },
      go: {
        rolling: { percent: 8, resetsAt: new Date(now + 3 * 3600_000).toISOString() },
        weekly: { percent: 22, resetsAt: new Date(now + 4 * 86400_000).toISOString() },
        monthly: { percent: 9, resetsAt: new Date(now + 25 * 86400_000).toISOString() },
      },
    }),
  };
}
