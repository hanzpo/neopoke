// `pnpm replay`: replay real gatekeeper turns through candidate models and write a
// side-by-side report, so a model switch is decided on Hanz's own traffic.
//
// Each turn runs the real stack: pi with neo's persona and the real manager tools,
// but NEOPOKE_DAEMON_URL points at a stub that records every call and answers
// with harmless placeholders, so nothing is delegated, sent or written.
//
//   pnpm replay --models opencode-go/glm-5.3-flash,opencode-go/mimo-v2.6-flash
//   options: --n 50 (turns)  --db <neopoke.db>  --turns <export.json>  --out <report.md>
//            --concurrency 3  --export <file.json|-> (write the turns and stop)
import { spawn } from "node:child_process";
import { createServer, type Server } from "node:http";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { DatabaseSync } from "node:sqlite";

const HERE = dirname(fileURLToPath(import.meta.url));
const OWNER = process.env.NEOPOKE_OWNER_NAME?.trim() || "Hanz";
const OWNER_MD = join(process.env.NEOPOKE_HOME || join(homedir(), ".neopoke"), "owner.md");
const PROFILE = existsSync(OWNER_MD) ? `## Who you're talking to\n\n${readFileSync(OWNER_MD, "utf8").trim()}` : "";
const PERSONA = readFileSync(join(HERE, "..", "prompts", "neo.md"), "utf8")
  .replace("{{owner_profile}}", PROFILE)
  .replaceAll("{{owner}}", OWNER);
const MANAGER_TOOLS = join(HERE, "..", "src", "manager", "tools.ts");

export interface ReplayTurn {
  id: number;
  ts: string;
  prompt: string;
  /** earlier turns in the same thread, oldest first */
  recent: { role: string; text: string }[];
  /** what the production gatekeeper actually replied */
  reference: string | null;
}

interface ToolCall {
  name: string;
  args: unknown;
}
interface RunResult {
  model: string;
  tools: ToolCall[];
  api: string[];
  reply: string;
  ms: number;
  tokens: { input: number; output: number };
  error?: string;
}

function arg(name: string, fallback?: string): string | undefined {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 ? process.argv[i + 1] : fallback;
}

/** The last n user turns that got a reply, each with up to 6 earlier turns of its thread. */
export function loadTurns(dbPath: string, n: number): ReplayTurn[] {
  const db = new DatabaseSync(dbPath, { readOnly: true });
  const users = db.prepare("select id, thread, text, ts from turns where role = 'user' order by id desc limit ?").all(n) as {
    id: number;
    thread: string;
    text: string;
    ts: string;
  }[];
  const before = db.prepare(
    "select role, text from turns where thread = ? and id < ? and role in ('user','assistant') order by id desc limit 6",
  );
  const next = db.prepare("select role, text from turns where thread = ? and id > ? order by id limit 1");
  const turns = users.map((u) => {
    const ref = next.get(u.thread, u.id) as { role: string; text: string } | undefined;
    return {
      id: u.id,
      ts: u.ts,
      prompt: u.text,
      recent: (before.all(u.thread, u.id) as { role: string; text: string }[]).reverse(),
      reference: ref?.role === "assistant" ? ref.text : null,
    };
  });
  db.close();
  return turns.reverse();
}

const LISTS = [
  /^\/tasks\?/,
  /^\/schedules$/,
  /^\/schedules\/\d+\/runs/,
  /^\/memory/,
  /^\/history/,
  /^\/settings$/,
  /^\/email\/search/,
  /^\/email\/threads\//,
  /^\/calendar\/events\?/,
  /^\/projects(?:\?|$)/,
  /^\/notes\/search/,
];

/** A daemon API stand-in: records calls, answers with empty lists or a placeholder object. */
function startStub(): Promise<{ server: Server; url: string; calls: Map<string, string[]> }> {
  const calls = new Map<string, string[]>();
  const server = createServer((req, res) => {
    let body = "";
    req.on("data", (d) => (body += d));
    req.on("end", () => {
      const room = String(req.headers["x-neopoke-room"] ?? "?");
      const line = `${req.method} ${req.url}${body ? ` ${body.slice(0, 300)}` : ""}`;
      calls.set(room, [...(calls.get(room) ?? []), line]);
      const path = req.url ?? "";
      const list = (req.method === "GET" && LISTS.some((r) => r.test(path))) || (req.method === "POST" && /^\/projects\/sync/.test(path));
      res.setHeader("content-type", "application/json");
      res.end(
        JSON.stringify(
          list
            ? []
            : {
                id: 999,
                ok: true,
                status: "queued",
                goal: "(replay)",
                removed: true,
                reset: true,
                value: null,
                message: "ok (replay stub)",
                items: [],
                headings: [],
                attachments: [],
                text: "(replay stub)",
              },
        ),
      );
    });
  });
  return new Promise((resolve) =>
    server.listen(0, "127.0.0.1", () => {
      const port = (server.address() as { port: number }).port;
      resolve({ server, url: `http://127.0.0.1:${port}`, calls });
    }),
  );
}

function context(turn: ReplayTurn): string {
  const lines = [
    "## Session context",
    `- This is a replay of a past turn from ${turn.ts}; answer as you would have then.`,
    `- Matrix room: replay. Owner: ${OWNER}.`,
  ];
  if (turn.recent.length) {
    lines.push("", "## Earlier in this conversation");
    for (const t of turn.recent) lines.push(`${t.role === "user" ? OWNER : "neo"}: ${t.text.slice(0, 1500)}`);
  }
  return lines.join("\n");
}

function runOne(model: string, turn: ReplayTurn, stubUrl: string, room: string, calls: Map<string, string[]>): Promise<RunResult> {
  const args = [
    "-p",
    "--mode",
    "json",
    "--no-session",
    "--no-extensions",
    "--no-builtin-tools",
    "-e",
    MANAGER_TOOLS,
    "--append-system-prompt",
    PERSONA,
    "--append-system-prompt",
    context(turn),
    "--model",
    model,
    turn.prompt,
  ];
  const env = { ...process.env, NEOPOKE_DAEMON_URL: stubUrl, NEOPOKE_ROOM_ID: room, NEOPOKE_API_TOKEN: "replay", NEOPOKE_ROLE: "worker" };
  const t0 = Date.now();
  return new Promise((resolve) => {
    const child = spawn("pi", args, { stdio: ["ignore", "pipe", "pipe"], env });
    let buf = "";
    let err = "";
    const tools: ToolCall[] = [];
    let reply = "";
    let tokens = { input: 0, output: 0 };
    let error: string | undefined;
    const onLine = (line: string) => {
      if (!line.trim()) return;
      let ev: any;
      try {
        ev = JSON.parse(line);
      } catch {
        return;
      }
      if (ev.type === "tool_execution_start") tools.push({ name: ev.toolName, args: ev.args });
      if (ev.type === "message_end" && ev.message?.role === "assistant") {
        const m = ev.message;
        const text = (m.content ?? [])
          .filter((c: any) => c.type === "text")
          .map((c: any) => c.text)
          .join("");
        if (text.trim()) reply = text;
        tokens = { input: tokens.input + (m.usage?.input ?? 0), output: tokens.output + (m.usage?.output ?? 0) };
        if (m.stopReason === "error") error = m.errorMessage ?? "model error";
      }
    };
    child.stdout.on("data", (d) => {
      buf += d.toString();
      let i;
      while ((i = buf.indexOf("\n")) >= 0) {
        onLine(buf.slice(0, i));
        buf = buf.slice(i + 1);
      }
    });
    child.stderr.on("data", (d) => (err += d.toString()));
    const timer = setTimeout(() => {
      error = "timed out after 180s";
      child.kill("SIGTERM");
    }, 180_000);
    child.on("close", (code) => {
      clearTimeout(timer);
      onLine(buf);
      if (code && !error) error = err.trim().split("\n").pop() || `pi exited ${code}`;
      resolve({ model, tools, api: calls.get(room) ?? [], reply, ms: Date.now() - t0, tokens, error });
    });
  });
}

async function pool<T, R>(items: T[], n: number, fn: (x: T) => Promise<R>): Promise<R[]> {
  const out: R[] = new Array(items.length);
  let next = 0;
  await Promise.all(
    Array.from({ length: Math.min(n, items.length) }, async () => {
      while (next < items.length) {
        const i = next++;
        out[i] = await fn(items[i]!);
      }
    }),
  );
  return out;
}

const clip = (s: string, n = 600) => (s.length > n ? `${s.slice(0, n)}…` : s);
const quote = (s: string) =>
  clip(s)
    .split("\n")
    .map((l) => `> ${l}`)
    .join("\n");

function report(models: string[], turns: ReplayTurn[], results: RunResult[][]): string {
  const out: string[] = [`# Gatekeeper replay, ${new Date().toISOString().slice(0, 16)}Z`, "", `${turns.length} turns.`, ""];
  out.push("| model | errors | turns with a tool call | median latency | output tokens |", "|---|---|---|---|---|");
  for (const [mi, m] of models.entries()) {
    const rs = results.map((r) => r[mi]!);
    const ms = rs.map((r) => r.ms).sort((a, b) => a - b);
    out.push(
      `| ${m} | ${rs.filter((r) => r.error).length} | ${rs.filter((r) => r.tools.length).length} | ${(ms[Math.floor(ms.length / 2)]! / 1000).toFixed(1)}s | ${rs.reduce((a, r) => a + r.tokens.output, 0)} |`,
    );
  }
  for (const [ti, t] of turns.entries()) {
    out.push("", `## Turn ${t.id} (${t.ts.slice(0, 16)})`, "", `**${OWNER}:**`, quote(t.prompt), "");
    if (t.reference) out.push("**Production reply:**", quote(t.reference), "");
    for (const r of results[ti]!) {
      out.push(`**${r.model}** (${(r.ms / 1000).toFixed(1)}s)${r.error ? ` ERROR: ${r.error}` : ""}`);
      for (const c of r.tools) out.push(`- tool \`${c.name}\` ${clip(JSON.stringify(c.args), 300)}`);
      if (r.reply) out.push(quote(r.reply));
      out.push("");
    }
  }
  return out.join("\n");
}

const n = Number(arg("n", "50"));
const turns: ReplayTurn[] = arg("turns")
  ? JSON.parse(readFileSync(arg("turns")!, "utf8"))
  : loadTurns(arg("db") ?? join(process.env.NEOPOKE_HOME ?? join(homedir(), ".neopoke"), "neopoke.db"), n);

if (arg("export")) {
  const json = JSON.stringify(turns, null, 1);
  if (arg("export") === "-") process.stdout.write(json + "\n");
  else writeFileSync(arg("export")!, json);
  console.error(`exported ${turns.length} turns to ${arg("export")}`);
  process.exit(0);
}

const models = (arg("models") ?? "").split(",").filter(Boolean);
if (!models.length) throw new Error("--models a,b is required");
const stub = await startStub();
const jobs = turns.flatMap((t, ti) => models.map((m, mi) => ({ t, ti, m, mi })));
let done = 0;
const flat = await pool(jobs, Number(arg("concurrency", "3")), async (j) => {
  const r = await runOne(j.m, j.t, stub.url, `replay-${j.ti}-${j.mi}`, stub.calls);
  console.error(
    `[${++done}/${jobs.length}] ${j.m} turn ${j.t.id}: ${r.error ?? `${r.tools.length} tool call(s)`} ${(r.ms / 1000).toFixed(1)}s`,
  );
  return r;
});
stub.server.close();
const results = turns.map((_, ti) => models.map((_, mi) => flat[ti * models.length + mi]!));
const md = report(models, turns, results);
const outPath = arg("out") ?? `replay-${new Date().toISOString().slice(0, 10)}.md`;
writeFileSync(outPath, md);
console.error(`report: ${outPath}`);
