// Wraps a `pi --mode rpc` subprocess. One instance per conversation.
// pi already carries the user's auth, extensions (incl. the neopoke router),
// and session persistence, so this just does prompt-in / reply-out.
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";

export interface PiRpcOptions {
  cwd: string;
  sessionName?: string;
  /** Extra args, e.g. ["--provider","anthropic"]. Model choice is left to the router. */
  args?: string[];
  /** Persona file appended to pi's system prompt (passed via --append-system-prompt). */
  systemPromptFile?: string;
  /** Per-session context (date, host, room) appended after the persona. */
  contextText?: string;
  /** Called with the router status line / notices pi emits, if any. */
  onNotice?: (text: string) => void;
}

interface Pending {
  resolve: (reply: string) => void;
  reject: (err: Error) => void;
  text: string;
  timer: NodeJS.Timeout;
}

export class PiRpc {
  private child: ChildProcessWithoutNullStreams;
  private buf = "";
  private pending: Pending | null = null;
  private ready: Promise<void>;
  private closed = false;
  private opts: PiRpcOptions;

  constructor(opts: PiRpcOptions) {
    this.opts = opts;
    const args = [
      "--mode",
      "rpc",
      ...(opts.sessionName ? ["--name", opts.sessionName] : []),
      ...(opts.systemPromptFile ? ["--append-system-prompt", opts.systemPromptFile] : []),
      ...(opts.contextText ? ["--append-system-prompt", opts.contextText] : []),
      ...(opts.args ?? []),
    ];
    this.child = spawn("pi", args, { cwd: opts.cwd, stdio: ["pipe", "pipe", "pipe"], env: process.env });
    this.child.stdout.setEncoding("utf8");
    this.child.stdout.on("data", (chunk: string) => this.onData(chunk));
    this.child.stderr.on("data", (d) => {
      const s = d.toString().trim();
      if (s) console.error(`[pi:${opts.sessionName ?? "?"}] ${s.slice(0, 400)}`);
    });
    this.child.on("exit", (code) => {
      this.closed = true;
      if (this.pending) this.finishPending(new Error(`pi exited with code ${code}`));
    });
    // pi is ready to accept a prompt as soon as it is spawned; no handshake needed.
    this.ready = Promise.resolve();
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
    if (!this.pending) {
      // Router notices arrive as extension notifications; surface them if wanted.
      return;
    }
    switch (ev.type) {
      case "message_end": {
        // Authoritative assistant text for this message.
        const msg = ev.message;
        if (msg?.role === "assistant" && Array.isArray(msg.content)) {
          const text = msg.content.filter((c: any) => c.type === "text").map((c: any) => c.text).join("");
          if (text.trim()) this.pending.text = text;
        }
        break;
      }
      case "agent_settled": {
        // Turn fully done: nothing more will come automatically.
        this.finishPending();
        break;
      }
      case "extension_error": {
        if (this.opts.onNotice) this.opts.onNotice(`extension error: ${ev.error ?? ev.message ?? "unknown"}`);
        break;
      }
    }
  }

  private finishPending(err?: Error) {
    if (!this.pending) return;
    const p = this.pending;
    this.pending = null;
    clearTimeout(p.timer);
    if (err) p.reject(err);
    else p.resolve(p.text || "(no response)");
  }

  /** Send a prompt and resolve with the assistant's final text when the turn settles. */
  async prompt(message: string, timeoutMs = 300_000): Promise<string> {
    await this.ready;
    if (this.closed) throw new Error("pi process is closed");
    if (this.pending) throw new Error("a prompt is already in flight for this session");
    return new Promise<string>((resolve, reject) => {
      const timer = setTimeout(() => this.finishPending(new Error("pi prompt timed out")), timeoutMs);
      this.pending = { resolve, reject, text: "", timer };
      this.send({ type: "prompt", message });
    });
  }

  private send(obj: unknown) {
    this.child.stdin.write(JSON.stringify(obj) + "\n");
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
