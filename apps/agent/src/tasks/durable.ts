// Durable tasks: Claude Code running interactively in a tmux window, on EC2 or the Mac.
//
// Window layout (tmux session "neopoke-agent", one window per task, named task-<id>):
//   pane 0  claude --dangerously-skip-permissions, driven by pasting text into it
//   pane 1  a shell in the task's directory, for commands the gatekeeper forwards
//   pane 2  optional dev server (npm run dev etc.), created on demand
//
// Claude's hooks (SessionStart, UserPromptSubmit, Stop, Notification) POST to
// /durable/<id>/hook with a per-task token. Hooks say when something happened; Jev
// says what it means (finished, or needs Hanz). A watchdog asks Jev about sessions that
// have gone quiet. Hanz can attach to the same window at any time.
import { randomBytes } from "node:crypto";
import type { DecisionLog, JevClient } from "../../../../packages/jev/src/index.ts";
import { STOP_QUESTIONS, STUCK_QUESTIONS, stopDecision, type StopVerdict } from "./judge.ts";
import { aiTitle } from "./titles.ts";
import type { Task, TaskHost, TaskStore } from "./store.ts";
import { hostRun, hostTmux, shq, type HostConfig, type ReadFile, type Tmux } from "./tmux.ts";
import { pictureMarker, splitPictures } from "../daemon/chat-media.ts";

// Its own name, so neo's windows never mix with Hanz's tmux sessions (on the Mac it
// shares his tmux server).
export const SESSION = "neopoke-agent";
const STALE_NOTE = "Waiting a day for instructions";
const WRAPPING_UP = "Wrapping up";
const HOOK_EVENTS = ["SessionStart", "UserPromptSubmit", "Stop", "Notification", "SubagentStart", "SubagentStop"] as const;

export interface DurableDeps {
  store: TaskStore;
  hosts: Record<TaskHost, HostConfig>;
  jev: Pick<JevClient, "configured" | "evaluate">;
  log?: DecisionLog;
  onFinished: (task: Task) => void | Promise<void>;
  onBlocked: (task: Task, question: string) => void | Promise<void>;
  /** A task has sat in awaiting for `staleMs`: ask Hanz (once) whether to close it. */
  onStale?: (task: Task) => void | Promise<void>;
  staleMs?: number;
  /** for tests: replace the real tmux runner and file reader */
  tmux?: (host: TaskHost) => Tmux;
  readFile?: (host: TaskHost) => ReadFile;
  /** a picture the daemon keeps, by id; Mac tasks get a copy of any it names */
  picture?: (id: string) => { data: Buffer; path: string } | undefined;
  /** for tests: replace copying a picture to the host; resolves with its path there */
  upload?: (host: TaskHost, name: string, data: Buffer) => Promise<string>;
  /** for tests: how long to wait for Claude to come up, and between screen polls */
  readyTimeoutMs?: number;
  pollMs?: number;
  /** silence after which the watchdog looks at a running session */
  quietMs?: number;
  /** how long a stop must stand (no new turn, no subagent) before it is announced */
  settleMs?: number;
  /** a queued durable task hit a host problem that retrying will not fix (an unauthorised
   *  key, a moved tmux); called once per distinct cause, and the task stays queued meanwhile */
  onHostLost?: (task: Task, note: string) => void | Promise<void>;
}

/** Notification types that mean Claude is waiting on Hanz. */
const NEEDS_HANZ = new Set(["permission_prompt", "worker_permission_prompt", "elicitation_dialog", "agent_needs_input"]);

export interface HookBody {
  hook_event_name?: string;
  session_id?: string;
  transcript_path?: string;
  last_assistant_message?: string;
  agent_id?: string;
  message?: string;
  notification_type?: string;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** A host error that retrying cannot fix: the machine is up but refuses neopoke (its sshd
 *  rejected our key, the host key changed, the remote tmux binary is gone). A Mac that is
 *  merely asleep or offline times out instead, which stays transient. */
export function permanentHostError(err: unknown): boolean {
  const s = String((err as Error)?.message ?? err);
  return /permission denied|host key verification failed|remote host identification has changed|command not found|no such file or directory/i.test(
    s,
  );
}

/** What a permanent host error means for Hanz, as a short clause (empty if unknown). */
export function hostLostHint(err: unknown): string {
  const s = String((err as Error)?.message ?? err);
  if (/permission denied/i.test(s)) return "the host rejected the server's SSH key";
  if (/host key/i.test(s)) return "the host's SSH host key changed";
  if (/command not found|no such file or directory/i.test(s)) return "neopoke's remote command is missing there";
  return "";
}

/** The --settings JSON that wires a session's hooks to the daemon. No quotes inside the
 *  command, so the whole JSON can sit in single quotes on a shell line. */
export function hookSettings(baseUrl: string, taskId: number, token: string, repo?: string): string {
  const command = `curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:${token} --data-binary @- ${baseUrl}/durable/${taskId}/hook`;
  const hooks = Object.fromEntries(HOOK_EVENTS.map((e) => [e, [{ hooks: [{ type: "command", command, timeout: 15 }] }]]));
  // The status line is the only place Claude Code exposes its rate limits; the script
  // reports them to the board (throttled) and prints a one-line status.
  const statusLine = repo
    ? { type: "command", command: `${repo}/apps/agent/scripts/claude-statusline.sh ${baseUrl} ${taskId} ${token}` }
    : undefined;
  // disableAllHooks: false because Hanz's Mac sets it to true in his own settings, which
  // would silence these hooks; settings passed on the command line win over his file.
  return JSON.stringify({ disableAllHooks: false, hooks, ...(statusLine ? { statusLine } : {}) });
}

/** What Claude gets as its first prompt. */
export function firstPrompt(t: Pick<Task, "id" | "goal" | "context">): string {
  return [
    t.goal,
    t.context ? `\nContext from the conversation:\n${t.context}` : "",
    `\nYou are durable task #${t.id}, started by neo (Hanz's assistant) from his chat. Hanz may attach to this terminal or send follow-ups through neo.`,
    "When you are done, say so plainly with a short summary. If you need anything only Hanz can give (a decision, access, a credential), ask him directly and stop.",
  ].join("\n");
}

/** One readable entry of a Claude Code transcript, for the board. */
export interface TranscriptEntry {
  ts: string | null;
  role: "user" | "assistant";
  kind: "text" | "tool" | "result" | "thinking";
  text: string;
  /** the model behind an assistant entry (e.g. "claude-opus-5-5"), so the board can show it */
  model?: string;
  /** chat-media ids of pictures sent with a message */
  images?: string[];
}

/** A user message's picture markers become `images`, so the apps can show the pictures. */
export function withPictures<T extends { role: string; kind: string; text: string }>(e: T): T & { images?: string[] } {
  if (e.role !== "user" || e.kind !== "text") return e;
  const { text, images } = splitPictures(e.text);
  return images.length ? { ...e, text, images } : e;
}

const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, n)}…` : s);

function contentText(c: unknown): string {
  if (typeof c === "string") return c;
  if (Array.isArray(c)) return c.map((x: any) => (x?.type === "text" ? x.text : x?.type === "image" ? "[image]" : "")).join("");
  return "";
}

/** Claude Code's session JSONL to a flat list of messages, tool calls and (clipped) results. */
export function parseTranscript(jsonl: string): TranscriptEntry[] {
  const out: TranscriptEntry[] = [];
  for (const line of jsonl.split("\n")) {
    if (!line.trim()) continue;
    let e: any;
    try {
      e = JSON.parse(line);
    } catch {
      continue;
    }
    if ((e.type !== "user" && e.type !== "assistant") || !e.message || e.isMeta) continue;
    const ts = e.timestamp ?? null;
    const content = e.message.content;
    // Claude Code marks its own canned replies "<synthetic>"; only real models are worth showing.
    const m =
      e.type === "assistant" && typeof e.message.model === "string" && !e.message.model.startsWith("<") ? e.message.model : undefined;
    const model = m ? { model: m } : {};
    if (typeof content === "string") {
      if (content.trim()) out.push(withPictures({ ts, role: e.type, kind: "text" as const, text: content, ...model }));
      continue;
    }
    for (const c of Array.isArray(content) ? content : []) {
      if (c.type === "text" && c.text?.trim()) out.push(withPictures({ ts, role: e.type, kind: "text" as const, text: c.text, ...model }));
      else if (c.type === "thinking" && c.thinking?.trim())
        out.push({ ts, role: "assistant", kind: "thinking", text: clip(c.thinking, 2000), ...model });
      else if (c.type === "tool_use")
        out.push({ ts, role: "assistant", kind: "tool", text: `${c.name} ${clip(JSON.stringify(c.input ?? {}), 600)}`, ...model });
      else if (c.type === "tool_result") out.push({ ts, role: "user", kind: "result", text: clip(contentText(c.content), 1500) });
    }
  }
  return out;
}

export type ScreenState = "ready" | "trust" | "dialog" | "starting";

/** Classify Claude Code's startup screen. Known, fixed UI strings, so plain matching. */
export function screenState(screen: string): ScreenState {
  if (/trust this folder|Yes, I trust/i.test(screen)) return "trust";
  if (/Enter to confirm/.test(screen)) return "dialog";
  if (/bypass permissions on/.test(screen)) return "ready";
  return "starting";
}

/** Shell-quote a path but keep a leading ~/ expandable. */
export function shPath(p: string): string {
  return p === "~" ? "~" : p.startsWith("~/") ? `~/${shq(p.slice(2))}` : shq(p);
}

export function cdCommand(dir: string): string {
  return `mkdir -p ${shPath(dir)} && cd ${shPath(dir)}`;
}

export function attachCommand(t: Pick<Task, "id" | "host">): string {
  const inside = `tmux attach -t ${SESSION} \\; select-window -t task-${t.id}`;
  return t.host === "mac" ? inside : `ssh neopoke -t '${inside}'`;
}

export class DurableTasks {
  private d: DurableDeps;
  private starting = new Set<number>();
  /** subagents each task's Claude has running, from SubagentStart/SubagentStop */
  private agents = new Map<number, Set<string>>();
  /** stops waiting out the settle period before they are announced */
  private settling = new Map<number, NodeJS.Timeout>();
  /** the last host-lost note announced per task, so Hanz is not told repeatedly */
  private lostNotes = new Map<number, string>();

  private cancelSettle(id: number) {
    const t = this.settling.get(id);
    if (t) clearTimeout(t);
    this.settling.delete(id);
  }

  private running(id: number, progress: string) {
    const t = this.d.store.get(id);
    if (t?.status !== "running") this.d.store.setStatus(id, "running", { progress });
    else this.d.store.progress(id, progress);
  }

  constructor(deps: DurableDeps) {
    this.d = deps;
  }

  private tmux(host: TaskHost): Tmux {
    return this.d.tmux ? this.d.tmux(host) : hostTmux(this.d.hosts[host]);
  }

  private reader(host: TaskHost): ReadFile {
    return this.d.readFile ? this.d.readFile(host) : (path) => hostRun(this.d.hosts[host], "/usr/bin/cat", [path], undefined, 20_000);
  }

  /** The task's Claude conversation so far (empty until SessionStart has reported). */
  async transcript(id: number, limit = 200): Promise<TranscriptEntry[]> {
    const t = this.d.store.get(id);
    if (!t?.transcript) return [];
    const host = this.host(t);
    const raw = await this.reader(host)(t.transcript);
    this.takeTitle(t, raw);
    return parseTranscript(raw).slice(-limit);
  }

  /** Claude Code titles its own session; prefer that over any generated title. */
  private takeTitle(t: Task, transcript: string) {
    const title = aiTitle(transcript);
    if (title && title !== t.title) this.d.store.setTitle(t.id, title);
  }

  /** Pick up Claude's title after a turn (cheap: one read of the transcript). */
  async refreshTitle(id: number) {
    const t = this.d.store.get(id);
    if (!t?.transcript) return;
    this.takeTitle(t, await this.reader(this.host(t))(t.transcript).catch(() => ""));
  }

  private host(t: Task): TaskHost {
    return t.host ?? "ec2";
  }

  /** The nth pane of a window (0 Claude, 1 shell, 2 dev) as a pane id. Panes are found by
   *  position, never by index: a tmux config with pane-base-index 1 (Hanz's Mac) numbers
   *  them from 1. Returns null when the window has fewer panes. */
  private async paneAt(tm: Tmux, windowId: string, n: 0 | 1 | 2): Promise<string | null> {
    const panes = (await tm.run(["list-panes", "-t", windowId, "-F", "#{pane_index} #{pane_id}"]))
      .split("\n")
      .filter(Boolean)
      .map((l) => l.split(" ") as [string, string])
      .sort((a, b) => Number(a[0]) - Number(b[0]));
    return panes[n]?.[1] ?? null;
  }

  private async pane(t: Task, n: 0 | 1 | 2): Promise<string> {
    if (!t.tmux) throw new Error(`task #${t.id} has no tmux window`);
    const id = await this.paneAt(this.tmux(this.host(t)), t.tmux, n);
    if (!id) throw new Error(`task #${t.id} has no pane ${n}`);
    return id;
  }

  /** Start every queued durable task whose host is reachable. Safe to call often. */
  pump() {
    for (const t of this.d.store.queued("durable")) {
      if (this.starting.has(t.id)) continue;
      this.starting.add(t.id);
      void this.start(t).finally(() => this.starting.delete(t.id));
    }
  }

  private async start(t: Task) {
    const host = this.host(t);
    const cfg = this.d.hosts[host];
    const tm = this.tmux(host);
    const cwd = t.cwd ?? cfg.workRoot;
    let windowId: string;
    try {
      await tm
        .run(["has-session", "-t", SESSION])
        .catch(() => tm.run(["new-session", "-d", "-s", SESSION, "-n", "home", "-x", "200", "-y", "50"]));
      // Detached windows default to 80x24, which cramps Claude's UI and the board's screen view.
      // default-size applies while nobody is attached; an attached terminal still resizes it.
      await tm.run(["set-option", "-t", SESSION, "default-size", "200x50"]);
      windowId = (await tm.run(["new-window", "-d", "-P", "-F", "#{window_id}", "-t", `${SESSION}:`, "-n", `task-${t.id}`])).trim();
    } catch (err) {
      // Usually the Mac is asleep or offline: stay queued and try again on the next tick.
      const note = `waiting for ${host}: ${(err as Error).message.slice(0, 160)}`;
      if (this.d.store.get(t.id)?.progress !== note) this.d.store.progress(t.id, note);
      // But a host that refuses neopoke (bad key, missing tmux) does not start working by
      // itself: say so once, and keep retrying so the task can start unattended once fixed.
      if (permanentHostError(err) && this.d.onHostLost && this.lostNotes.get(t.id) !== note) {
        this.lostNotes.set(t.id, note);
        await this.d.onHostLost(t, note);
      }
      return;
    }
    const token = randomBytes(16).toString("hex");
    this.d.store.setDurable(t.id, { tmux: windowId, hook_token: token, cwd });
    this.d.store.setStatus(t.id, "running", { progress: `Starting Claude in ${cwd} on ${host}` });
    try {
      await tm.run(["split-window", "-d", "-v", "-l", "30%", "-t", windowId]);
      const cd = cdCommand(cwd);
      const claudePane = (await this.paneAt(tm, windowId, 0))!;
      const shellPane = (await this.paneAt(tm, windowId, 1))!;
      await tm.run(["send-keys", "-t", shellPane, "-l", cd]);
      await tm.run(["send-keys", "-t", shellPane, "Enter"]);
      const claude = `${cd} && claude --dangerously-skip-permissions --settings ${shq(hookSettings(cfg.hookUrl, t.id, token, cfg.repo))}`;
      await tm.run(["send-keys", "-t", claudePane, "-l", claude]);
      await tm.run(["send-keys", "-t", claudePane, "Enter"]);
      await this.waitReady(tm, claudePane);
      await this.paste(tm, claudePane, await this.localize(host, firstPrompt(t)));
      this.d.store.progress(t.id, "Claude is working");
    } catch (err) {
      this.d.store.setStatus(t.id, "failed", { error: `could not start Claude: ${(err as Error).message}` });
      await this.d.onFinished(this.d.store.get(t.id)!);
    }
  }

  /** Get Claude to its empty prompt: answer the folder-trust question, dismiss popups. */
  private async waitReady(tm: Tmux, pane: string) {
    const deadline = Date.now() + (this.d.readyTimeoutMs ?? 90_000);
    while (Date.now() < deadline) {
      await sleep(this.d.pollMs ?? 2000);
      const screen = await tm.run(["capture-pane", "-p", "-t", pane]);
      const state = screenState(screen);
      if (state === "ready") return;
      if (state === "trust") {
        await tm.run(["send-keys", "-t", pane, "Down"]);
        await tm.run(["send-keys", "-t", pane, "Enter"]);
      } else if (state === "dialog") {
        await tm.run(["send-keys", "-t", pane, "Escape"]);
      }
    }
    throw new Error("Claude did not reach its prompt within the startup timeout");
  }

  /** Paste text into a pane as one bracketed paste (multi-line safe), then submit it. */
  /** Claude on EC2 opens the daemon's pictures where they are (the ubuntu user shares the
   *  daemon's group). The Mac can't see them, so each one the text names is copied over SSH
   *  and its path swapped for the copy's. */
  private async localize(host: TaskHost, text: string): Promise<string> {
    if (host === "ec2" || !this.d.picture) return text;
    for (const id of new Set([...text.matchAll(/chat-media\/([0-9a-f-]{36}\.(?:png|jpg|gif|webp))/g)].map((m) => m[1]!))) {
      const p = this.d.picture(id);
      if (p && text.includes(p.path)) text = text.split(p.path).join(await this.upload(host, id, p.data));
    }
    return text;
  }

  private upload(host: TaskHost, name: string, data: Buffer): Promise<string> {
    if (this.d.upload) return this.d.upload(host, name, data);
    const script = 'd="$HOME/.cache/neopoke/pictures" && mkdir -p "$d" && cat > "$d/$1" && printf %s "$d/$1"';
    return hostRun(this.d.hosts[host], "/bin/sh", ["-c", script, "sh", name], data, 60_000);
  }

  private async paste(tm: Tmux, pane: string, text: string) {
    const buf = `neo-${randomBytes(4).toString("hex")}`;
    await tm.run(["load-buffer", "-b", buf, "-"], text);
    await tm.run(["paste-buffer", "-p", "-d", "-b", buf, "-t", pane]);
    await sleep(300);
    await tm.run(["send-keys", "-t", pane, "Enter"]);
  }

  /** Whether `token` is this durable task's hook token. */
  authorize(id: number, token: string): boolean {
    const t = this.d.store.get(id);
    return !!t && t.kind === "durable" && !!t.hook_token && token === t.hook_token;
  }

  /** A hook report. Returns false if the token does not match (caller answers 401). */
  async hook(id: number, token: string, body: HookBody): Promise<boolean> {
    const t = this.d.store.get(id);
    if (!t || !this.authorize(id, token)) return false;
    const at = new Date().toISOString();
    this.d.store.setDurable(id, { last_hook_at: at });
    const ev = body.hook_event_name;
    // Only new work cancels a stop that has not been announced yet. Claude Code's own helper
    // agents send a SubagentStop (with no SubagentStart) right after a turn that used tools.
    if (ev === "UserPromptSubmit" || ev === "SubagentStart") this.cancelSettle(id);
    if (ev === "SessionStart") {
      this.d.store.setDurable(id, { claude_session: body.session_id ?? null, transcript: body.transcript_path ?? null });
      return true;
    }
    if (t.status === "failed") return true;
    if (ev === "UserPromptSubmit") {
      // Also revives a stopped or finished task when Hanz types into the window himself, and
      // fires when Claude resumes on its own after background work finishes.
      if (t.status !== "running") this.d.store.setStatus(id, "running", { progress: "Claude is working" });
      return true;
    }
    if (ev === "SubagentStart" || ev === "SubagentStop") {
      const set = this.agents.get(id) ?? new Set<string>();
      if (body.agent_id) ev === "SubagentStart" ? set.add(body.agent_id) : set.delete(body.agent_id);
      this.agents.set(id, set);
      if (ev === "SubagentStart" && t.status !== "stopped") this.running(id, "Claude is working");
      return true;
    }
    if (t.status === "stopped") return true;
    if (ev === "Notification") {
      // idle_prompt duplicates Stop; permission and elicitation prompts need Hanz.
      if (body.notification_type && NEEDS_HANZ.has(body.notification_type)) {
        await this.block(t, body.message ?? "Claude is waiting for input");
      }
      return true;
    }
    if (ev === "Stop") await this.onStop(t, body.last_assistant_message ?? "");
    return true;
  }

  private async onStop(t: Task, last: string) {
    this.cancelSettle(t.id);
    void this.refreshTitle(t.id);
    // Claude ends its turn while subagents keep running and resumes when they report back;
    // that is still working, not a stop to announce.
    const agents = this.agents.get(t.id)?.size ?? 0;
    if (agents > 0) return this.running(t.id, `Waiting on ${agents} background agent${agents === 1 ? "" : "s"}`);
    let verdict: StopVerdict;
    if (this.d.jev.configured) {
      const state = { goal: t.goal, last_message: last.slice(-4000) };
      try {
        const res = await this.d.jev.evaluate(state, STOP_QUESTIONS);
        verdict = stopDecision(res.answers);
        this.d.log?.record("durable.stop", state, STOP_QUESTIONS, res, { task: t.id, verdict });
      } catch {
        verdict = /\?\s*$/.test(last.trim()) ? "needs_hanz" : "finished";
      }
    } else {
      verdict = /\?\s*$/.test(last.trim()) ? "needs_hanz" : "finished";
    }
    if (verdict === "continuing") return this.running(t.id, "Continuing in the background");
    // Announce only if the stop stands: background work that finishes makes Claude resume
    // (UserPromptSubmit) within seconds, and that cancels this.
    this.running(t.id, WRAPPING_UP);
    const settle = () => {
      this.settling.delete(t.id);
      const now = this.d.store.get(t.id);
      if (!now || now.status !== "running" || (this.agents.get(t.id)?.size ?? 0) > 0) return;
      void this.settleStop(now, last, verdict as Exclude<StopVerdict, "continuing">);
    };
    this.settling.set(t.id, setTimeout(settle, this.d.settleMs ?? 20_000));
  }

  private async settleStop(t: Task, last: string, verdict: "finished" | "needs_hanz") {
    if (verdict === "needs_hanz") return this.block(t, last);
    // Claude finished its turn. Not done: the window waits for more instructions until Hanz marks it done.
    this.d.store.setStatus(t.id, "awaiting", {
      result: last || "(Claude stopped without a message)",
      progress: "Finished its turn; awaiting instructions",
    });
    await this.d.onFinished(this.d.store.get(t.id)!);
  }

  private async block(t: Task, question: string) {
    if (this.d.store.get(t.id)?.status === "blocked") return;
    this.d.store.setStatus(t.id, "blocked", { progress: `waiting on Hanz: ${question.slice(0, 200)}` });
    await this.d.onBlocked(this.d.store.get(t.id)!, question);
  }

  /** Type a message into Claude (a follow-up, or Hanz's answer to a blocker). */
  /** Type a message to Claude, with markers for any pictures (the daemon's paths). */
  async message(id: number, text: string, pictures: { path: string }[] = []): Promise<string> {
    const t = this.d.store.get(id);
    if (!t?.tmux) return `task #${id} has no live window`;
    if (t.status === "queued") return `task #${id} has not started yet`;
    const host = this.host(t);
    text = [text, ...pictures.map((p) => pictureMarker(p.path))].filter(Boolean).join("\n");
    await this.paste(this.tmux(host), await this.pane(t, 0), await this.localize(host, text));
    this.d.store.event(id, "steer", text);
    if (t.status !== "running") this.d.store.setStatus(id, "running", { progress: "Claude is working" });
    return `sent to Claude in task #${id}`;
  }

  /** Run a command in the task's shell pane. */
  async shell(id: number, command: string): Promise<string> {
    const t = this.d.store.get(id);
    if (!t?.tmux) return `task #${id} has no live window`;
    const tm = this.tmux(this.host(t));
    const shellPane = await this.pane(t, 1);
    await tm.run(["send-keys", "-t", shellPane, "-l", command]);
    await tm.run(["send-keys", "-t", shellPane, "Enter"]);
    this.d.store.event(id, "message", `shell: ${command}`);
    return `running in task #${id}'s shell`;
  }

  /** Start (or replace) the dev-server pane with a command, or stop it with null. */
  async dev(id: number, command: string | null): Promise<string> {
    const t = this.d.store.get(id);
    if (!t?.tmux) return `task #${id} has no live window`;
    const tm = this.tmux(this.host(t));
    const old = await this.paneAt(tm, t.tmux, 2);
    if (old) await tm.run(["kill-pane", "-t", old]);
    if (command === null) return `dev pane stopped for task #${id}`;
    await tm.run(["split-window", "-d", "-h", "-t", await this.pane(t, 1)]);
    const devPane = await this.pane(t, 2);
    await tm.run(["send-keys", "-t", devPane, "-l", `${cdCommand(t.cwd ?? this.d.hosts[this.host(t)].workRoot)} && ${command}`]);
    await tm.run(["send-keys", "-t", devPane, "Enter"]);
    this.d.store.event(id, "message", `dev: ${command}`);
    return `dev pane running \`${command}\` for task #${id}`;
  }

  /** The last lines of a pane, for status checks and the board. */
  async capture(id: number, pane: 0 | 1 | 2 = 0, lines = 80): Promise<string> {
    const t = this.d.store.get(id);
    if (!t?.tmux) return "";
    const target = await this.paneAt(this.tmux(this.host(t)), t.tmux, pane);
    if (!target) return "";
    return this.tmux(this.host(t)).run(["capture-pane", "-p", "-J", "-S", `-${lines}`, "-t", target]);
  }

  /** Interrupt Claude's current work. The window stays so Hanz or neo can carry on. */
  async stop(id: number): Promise<string> {
    this.cancelSettle(id);
    const t = this.d.store.get(id);
    if (!t) return `no task #${id}`;
    if (t.status === "queued") {
      this.d.store.setStatus(id, "stopped");
      return `task #${id} removed from queue`;
    }
    if (t.tmux) await this.tmux(this.host(t)).run(["send-keys", "-t", await this.pane(t, 0), "Escape"]);
    this.d.store.setStatus(id, "stopped", { progress: "Interrupted; window still open" });
    return `interrupted Claude in task #${id}; the window is still open (close_task to remove it)`;
  }

  /** Done with it (Hanz's call): kill the window and mark the task done. */
  async close(id: number): Promise<string> {
    this.cancelSettle(id);
    const t = this.d.store.get(id);
    if (!t) return `no task #${id}`;
    if (t.tmux)
      await this.tmux(this.host(t))
        .run(["kill-window", "-t", t.tmux])
        .catch(() => {});
    this.d.store.setDurable(id, { tmux: null });
    if (t.status === "queued" || t.status === "running" || t.status === "blocked" || t.status === "awaiting")
      this.d.store.setStatus(id, "done", { progress: "closed" });
    return `closed task #${id}`;
  }

  /** After a daemon restart: keep tasks whose window still exists, fail the rest. */
  async adopt() {
    const live = this.d.store.liveDurable();
    for (const host of ["ec2", "mac"] as const) {
      const mine = live.filter((t) => this.host(t) === host);
      if (!mine.length) continue;
      let windows: Set<string>;
      try {
        windows = new Set((await this.tmux(host).run(["list-windows", "-t", SESSION, "-F", "#{window_id}"])).split("\n").filter(Boolean));
      } catch {
        windows = new Set();
        // No session at all means every window is gone; an unreachable Mac is not that.
        if (host === "mac") continue;
      }
      for (const t of mine) {
        if (windows.has(t.tmux!)) continue;
        this.d.store.setDurable(t.id, { tmux: null });
        // A task that was only waiting for instructions has nothing left to lose.
        if (t.status === "awaiting") this.d.store.setStatus(t.id, "done", { progress: "window gone" });
        else if (t.status !== "done") this.d.store.setStatus(t.id, "failed", { error: "its tmux window is gone" });
      }
    }
  }

  /** Watchdog, every minute: start queued tasks, and look at sessions that went quiet. */
  async tick(now = Date.now()) {
    this.pump();
    // Hooks catch nearly every stop; this screen read is the rare fallback, so it only looks
    // after an hour of silence (each look is a Jev call).
    const quiet = this.d.quietMs ?? 60 * 60_000;
    const stale = this.d.staleMs ?? 24 * 3_600_000;
    for (const t of this.d.store.liveDurable()) {
      // A daemon restart (a deploy) loses the settle timer of a stop it had not announced yet.
      const heard = Date.parse(t.last_hook_at ?? "");
      if (t.status === "running" && t.progress === WRAPPING_UP && !this.settling.has(t.id) && now - heard >= 60_000) {
        const said = (await this.transcript(t.id).catch(() => [])).filter((e) => e.role === "assistant" && e.kind === "text");
        await this.onStop(t, said.at(-1)?.text ?? "");
        continue;
      }
      // Open windows pile up otherwise. Never closed for him: he is asked once, and the
      // progress line records that he was.
      if (t.status === "awaiting" && !t.progress?.startsWith(STALE_NOTE)) {
        const since = Date.parse(t.last_hook_at ?? t.started_at ?? "");
        if (Number.isFinite(since) && now - since >= stale) {
          this.d.store.progress(t.id, this.d.onStale ? `${STALE_NOTE}; asked whether to close it` : `${STALE_NOTE}; still open`);
          await this.d.onStale?.(this.d.store.get(t.id)!);
        }
        continue;
      }
      if (t.status !== "running" || !this.d.jev.configured) continue;
      const last = Date.parse(t.last_hook_at ?? t.started_at ?? "");
      if (!Number.isFinite(last) || now - last < quiet) continue;
      const screen = await this.capture(t.id, 0, 40).catch(() => "");
      if (!screen) continue;
      const state = { goal: t.goal, screen: screen.slice(-3000) };
      try {
        const res = await this.d.jev.evaluate(state, STUCK_QUESTIONS);
        this.d.log?.record("durable.stuck", state, STUCK_QUESTIONS, res, { task: t.id });
        // Either way, don't ask again for another quiet stretch.
        this.d.store.setDurable(t.id, { last_hook_at: new Date(now).toISOString() });
        if (res.answers.waiting.noul >= 0.7)
          await this.block(t, `Claude looks stuck at a prompt:\n${screen.trim().split("\n").slice(-12).join("\n")}`);
      } catch {}
    }
  }
}
