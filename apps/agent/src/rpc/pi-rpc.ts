// Wraps a `pi --mode rpc` subprocess. One instance per conversation or worker.
// pi already carries the user's auth, extensions (incl. the neopoke router),
// and session persistence, so this just does prompt-in / reply-out, plus
// steer (mid-run redirect) and abort (stop the run).
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";

export interface PiRpcOptions {
  cwd: string;
  sessionName?: string;
  /** Extra args, e.g. ["--no-builtin-tools"]. Model choice is left to the router. */
  args?: string[];
  /** Persona file appended to pi's system prompt (passed via --append-system-prompt). */
  systemPromptFile?: string;
  /** Per-session context appended after the persona. */
  contextText?: string;
  /** Extension files to load with -e (e.g. the manager's task tools). */
  extensions?: string[];
  /** Extra environment for the pi process. */
  env?: Record<string, string>;
  /** Run pi as this user via sudo (sudoers must allow it). The env is then NOT inherited
   *  from the daemon: only `env` plus PATH/LANG are passed, so secrets stay with the daemon. */
  runAs?: string;
  onNotice?: (text: string) => void;
  /** Called with each assistant text chunk as it streams (workers use this for progress). */
  onDelta?: (delta: string) => void;
  /** Called when a tool starts, for progress reporting. */
  onTool?: (name: string) => void;
  /** Called with each finished message, tool call and tool result, for the task's transcript. */
  onEntry?: (entry: { role: "user" | "assistant"; kind: "text" | "tool" | "result" | "thinking"; text: string }) => void;
}

/** pi's ImageContent: base64 bytes plus their type. */
export interface PiImage {
  type: "image";
  data: string;
  mimeType: string;
}

interface Pending {
  message: string;
  images?: PiImage[];
  resolve: (reply: string) => void;
  reject: (err: Error) => void;
  text: string;
  timer?: NodeJS.Timeout;
  timeoutMs: number;
  started: boolean;
}

export class PiRpc {
  private child: ChildProcessWithoutNullStreams;
  private buf = "";
  private queue: Pending[] = [];
  private current: Pending | null = null;
  private closed = false;
  private opts: PiRpcOptions;
  private aborting = false;

  constructor(opts: PiRpcOptions) {
    this.opts = opts;
    const args = [
      "--mode",
      "rpc",
      ...(opts.sessionName ? ["--name", opts.sessionName] : []),
      ...(opts.systemPromptFile ? ["--append-system-prompt", opts.systemPromptFile] : []),
      ...(opts.contextText ? ["--append-system-prompt", opts.contextText] : []),
      ...(opts.extensions ?? []).flatMap((e) => ["-e", e]),
      ...(opts.args ?? []),
    ];
    if (opts.runAs) {
      const env = { PATH: process.env.PATH ?? "/usr/local/bin:/usr/bin:/bin", LANG: process.env.LANG ?? "C.UTF-8", ...(opts.env ?? {}) };
      // sudoers grants SETENV for this one command, so VAR=value args are the whole env.
      const envArgs = Object.entries(env)
        .filter(([, v]) => v !== "")
        .map(([k, v]) => `${k}=${v}`);
      this.child = spawn("sudo", ["-n", "-u", opts.runAs, "-H", ...envArgs, "/usr/local/bin/pi", ...args], {
        cwd: opts.cwd,
        stdio: ["pipe", "pipe", "pipe"],
        env,
      });
    } else {
      this.child = spawn("pi", args, { cwd: opts.cwd, stdio: ["pipe", "pipe", "pipe"], env: { ...process.env, ...(opts.env ?? {}) } });
    }
    this.child.stdout.setEncoding("utf8");
    this.child.stdout.on("data", (chunk: string) => this.onData(chunk));
    this.child.stderr.on("data", (d) => {
      const s = d.toString().trim();
      if (s) console.error(`[pi:${opts.sessionName ?? "?"}] ${s.slice(0, 400)}`);
    });
    this.child.on("exit", (code) => {
      this.closed = true;
      const err = new Error(`pi exited with code ${code}`);
      if (this.current) this.finish(err);
      for (const p of this.queue.splice(0)) p.reject(err);
    });
  }

  private onData(chunk: string) {
    this.buf += chunk;
    // Strict JSONL: split on LF only (see rpc.md).
    let idx: number;
    while ((idx = this.buf.indexOf("\n")) >= 0) {
      const line = this.buf.slice(0, idx).replace(/\r$/, "");
      this.buf = this.buf.slice(idx + 1);
      if (!line.trim()) continue;
      let ev: any;
      try {
        ev = JSON.parse(line);
      } catch {
        continue;
      }
      this.onEvent(ev);
    }
  }

  private onEvent(ev: any) {
    if (!this.current) return;
    switch (ev.type) {
      case "message_update": {
        const e = ev.assistantMessageEvent;
        if (e?.type === "text_delta" && this.opts.onDelta) this.opts.onDelta(e.delta);
        if (e?.type === "toolcall_start" && this.opts.onTool) this.opts.onTool(e.toolName);
        break;
      }
      case "message_end": {
        const msg = ev.message;
        if (this.opts.onEntry) this.entries(msg);
        if (msg?.role === "assistant" && Array.isArray(msg.content)) {
          const text = msg.content
            .filter((c: any) => c.type === "text")
            .map((c: any) => c.text)
            .join("");
          if (text.trim()) this.current.text = text;
        }
        break;
      }
      case "agent_settled":
        this.finish();
        break;
      case "extension_error":
        this.opts.onNotice?.(`extension error: ${ev.error ?? ev.message ?? "unknown"}`);
        break;
    }
  }

  private entries(msg: any) {
    const emit = this.opts.onEntry!;
    const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, n)}…` : s);
    if (msg?.role === "assistant" && Array.isArray(msg.content)) {
      for (const c of msg.content) {
        if (c.type === "text" && c.text?.trim()) emit({ role: "assistant", kind: "text", text: c.text });
        else if (c.type === "thinking" && c.thinking?.trim()) emit({ role: "assistant", kind: "thinking", text: clip(c.thinking, 2000) });
        else if (c.type === "toolCall")
          emit({ role: "assistant", kind: "tool", text: `${c.name} ${clip(JSON.stringify(c.arguments ?? {}), 600)}` });
      }
    } else if (msg?.role === "toolResult") {
      const text = (Array.isArray(msg.content) ? msg.content : [])
        .map((c: any) => (c.type === "text" ? c.text : c.type === "image" ? "[image]" : ""))
        .join("");
      emit({ role: "user", kind: "result", text: clip(text, 1500) });
    }
  }

  private finish(err?: Error) {
    const p = this.current;
    if (!p) return;
    this.current = null;
    if (p.timer) clearTimeout(p.timer);
    if (err) p.reject(err);
    else if (this.aborting) {
      this.aborting = false;
      p.resolve(p.text || "(stopped)");
    } else p.resolve(p.text || "(no response)");
    this.pump();
  }

  private pump() {
    if (this.current || this.closed) return;
    const next = this.queue.shift();
    if (!next) return;
    this.current = next;
    next.started = true;
    next.timer = setTimeout(() => this.finish(new Error("pi prompt timed out")), next.timeoutMs);
    this.send({ type: "prompt", message: next.message, ...(next.images?.length ? { images: next.images } : {}) });
  }

  /** Send a prompt; resolves with the assistant's final text when that turn settles. Serialized per process. */
  prompt(message: string, timeoutMs = 300_000, images?: PiImage[]): Promise<string> {
    if (this.closed) return Promise.reject(new Error("pi process is closed"));
    return new Promise<string>((resolve, reject) => {
      this.queue.push({ message, images, resolve, reject, text: "", timeoutMs, started: false });
      this.pump();
    });
  }

  /** Mid-run redirect: delivered before the next model call. No-op if idle (use prompt instead). */
  steer(message: string, images?: PiImage[]): boolean {
    if (this.closed || !this.current) return false;
    this.send({ type: "steer", message, ...(images?.length ? { images } : {}) });
    return true;
  }

  /** Stop the current run. The in-flight prompt resolves with whatever text exists. */
  abort(): boolean {
    if (this.closed || !this.current) return false;
    this.aborting = true;
    this.send({ type: "abort" });
    return true;
  }

  private send(obj: unknown) {
    try {
      this.child.stdin.write(JSON.stringify(obj) + "\n");
    } catch {
      /* exit handler will reject */
    }
  }

  close() {
    if (this.closed) return;
    this.closed = true;
    try {
      this.send({ type: "exit" });
    } catch {
      /* ignore */
    }
    this.child.kill("SIGTERM");
  }
}
