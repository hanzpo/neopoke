// Runs tasks as worker subagents: one `pi --mode rpc` per task, full tools,
// in the shared workspace. Reports completion to whoever is listening (the
// daemon, which tells the manager, which tells the user).
import { join } from "node:path";
import { PiRpc } from "../rpc/pi-rpc.ts";
import { pictureMarker } from "../daemon/chat-media.ts";
import { TaskStore, type Task } from "./store.ts";

export interface RunnerOptions {
  workspace: string;
  workerPromptFile: string;
  /** pi extensions to load into every worker (e.g. the browse tool) */
  workerExtensions?: string[];
  /** extra env for workers (e.g. NEOPOKE_BROWSER_URL) */
  workerEnv?: Record<string, string>;
  /** model for each new worker ("provider/model"); read per spawn so models.yaml edits apply */
  workerModel?: () => string;
  /** run workers as this OS user (privilege split); undefined = same user as the daemon */
  workerUser?: string;
  /** audit sink: every worker tool call is recorded with its task id */
  audit?: (entry: Record<string, unknown>) => void;
  maxConcurrent?: number | (() => number);
  /** wall-clock cap per worker turn */
  turnTimeoutMs?: number;
  onFinished: (task: Task) => void | Promise<void>;
  onBlocked: (task: Task, question: string) => void | Promise<void>;
}

const BLOCKED_RE = /^\s*BLOCKED:\s*(.+)$/ms;

export class TaskRunner {
  private store: TaskStore;
  private opts: RunnerOptions;
  private workers = new Map<number, PiRpc>();

  constructor(store: TaskStore, opts: RunnerOptions) {
    this.store = store;
    this.opts = opts;
  }

  /** Start queued tasks up to the concurrency cap. Call after every state change. */
  pump() {
    const mc = this.opts.maxConcurrent;
    const max = typeof mc === "function" ? mc() : (mc ?? 3);
    while (this.store.countRunning() < max) {
      const next = this.store.nextQueued();
      if (!next) break;
      void this.run(next);
    }
  }

  private async run(task: Task) {
    this.store.setStatus(task.id, "running");
    const worker = new PiRpc({
      cwd: this.opts.workspace,
      sessionName: `task-${task.id}`,
      systemPromptFile: this.opts.workerPromptFile,
      extensions: this.opts.workerExtensions,
      args: this.opts.workerModel ? ["--model", this.opts.workerModel()] : undefined,
      env: { ...this.opts.workerEnv, NEOPOKE_ARTIFACT_DIR: join(this.opts.workspace, ".artifacts", `task-${task.id}`) },
      runAs: this.opts.workerUser,
      contextText: `## Task #${task.id}\n\nGoal: ${task.goal}${task.context ? `\n\nContext from the manager:\n${task.context}` : ""}`,
      onTool: (name) => {
        this.store.progress(task.id, `using ${name}`);
        this.opts.audit?.({ actor: "worker", task: task.id, tool: name });
      },
      onNotice: (t) => this.store.event(task.id, "message", t),
      onEntry: (e) => this.store.appendLog(task.id, e),
    });
    this.workers.set(task.id, worker);
    this.store.appendLog(task.id, { role: "user", kind: "text", text: task.context ? `${task.goal}\n\n${task.context}` : task.goal });
    try {
      const reply = await worker.prompt(
        `Do the task. When finished, give your final report. If you cannot proceed without an answer from Hanz, reply with a single line starting with "BLOCKED:" followed by the question.`,
        this.opts.turnTimeoutMs ?? 30 * 60 * 1000,
      );
      await this.settle(task.id, reply);
    } catch (err) {
      const cur = this.store.get(task.id);
      if (cur?.status === "stopped") return; // abort path already handled
      this.store.setStatus(task.id, "failed", { error: (err as Error).message });
      this.workers.get(task.id)?.close();
      this.workers.delete(task.id);
      await this.opts.onFinished(this.store.get(task.id)!);
      this.pump();
    }
  }

  /** Interpret a worker's final text: blocked question, or a result. */
  private async settle(id: number, reply: string) {
    const cur = this.store.get(id);
    if (!cur || cur.status === "stopped") return;
    const m = reply.match(BLOCKED_RE);
    if (m) {
      this.store.setStatus(id, "blocked", { progress: `waiting on: ${m[1]!.trim().slice(0, 200)}` });
      await this.opts.onBlocked(this.store.get(id)!, m[1]!.trim());
      return; // worker stays alive for the answer
    }
    this.store.setStatus(id, "done", { result: reply });
    this.workers.get(id)?.close();
    this.workers.delete(id);
    await this.opts.onFinished(this.store.get(id)!);
    this.pump();
  }

  /** Deliver a message to a running (steer) or blocked (resume) worker. */
  /** `pictures` go to the model as images, with their paths in the text for its tools. */
  async message(id: number, text: string, pictures: { mime: string; data: Buffer; path: string }[] = []): Promise<string> {
    const task = this.store.get(id);
    const worker = this.workers.get(id);
    if (!task || !worker) return `task #${id} has no live worker`;
    text = [text, ...pictures.map((p) => pictureMarker(p.path))].filter(Boolean).join("\n");
    const images = pictures.map((p) => ({ type: "image" as const, data: p.data.toString("base64"), mimeType: p.mime }));
    this.store.event(id, "steer", text);
    this.store.appendLog(id, { role: "user", kind: "text", text });
    if (task.status === "blocked") {
      this.store.setStatus(id, "running");
      worker
        .prompt(text, this.opts.turnTimeoutMs ?? 30 * 60 * 1000, images)
        .then((reply) => this.settle(id, reply))
        .catch((err) => {
          this.store.setStatus(id, "failed", { error: (err as Error).message });
          worker.close();
          this.workers.delete(id);
          void this.opts.onFinished(this.store.get(id)!);
          this.pump();
        });
      return `resumed task #${id}`;
    }
    return worker.steer(text, images) ? `steered task #${id}` : `task #${id} is idle; nothing to steer`;
  }

  stop(id: number): string {
    const task = this.store.get(id);
    if (!task) return `no task #${id}`;
    const worker = this.workers.get(id);
    if (task.status === "queued") {
      this.store.setStatus(id, "stopped");
      return `task #${id} removed from queue`;
    }
    if (!worker) return `task #${id} is not running (${task.status})`;
    this.store.setStatus(id, "stopped");
    worker.abort();
    setTimeout(() => {
      worker.close();
      this.workers.delete(id);
      this.pump();
    }, 1500);
    return `stopping task #${id}`;
  }

  shutdown() {
    for (const w of this.workers.values()) w.close();
    this.workers.clear();
  }
}
