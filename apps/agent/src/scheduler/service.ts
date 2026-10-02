import { spawn } from "node:child_process";
import { realpath } from "node:fs/promises";
import { isAbsolute, relative, resolve } from "node:path";
import { cronMatches, parseCron } from "./cron.ts";
import { ScheduleStore, type ScheduleJob } from "./store.ts";
import { TaskStore } from "../tasks/store.ts";
import { TaskRunner } from "../tasks/runner.ts";

const FAILURE_ERROR_CHARS = 500;
const FAILURE_OUTPUT_CHARS = 2000;

/** Keep failure notices useful without forwarding an unbounded script log or
 * common credential forms to Matrix/the manager. Full output remains in run history. */
export function formatScriptFailure(error: string, output: string): string {
  const sanitize = (value: string) =>
    value
      .replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, "")
      .replace(/\bAuthorization\s*[:=]\s*(?:Bearer\s+)?[^\s,;]+/gi, "Authorization: [REDACTED]")
      .replace(/\bBearer\s+[A-Za-z0-9._~+/=-]+/gi, "Bearer [REDACTED]")
      .replace(
        /\b(access[_-]?token|refresh[_-]?token|client[_-]?secret|api[_-]?key|password)(\s*["']?\s*[:=]\s*["']?)([^\s"',;}]+)/gi,
        "$1$2[REDACTED]",
      )
      .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, "");
  const cleanError = sanitize(error).trim().slice(-FAILURE_ERROR_CHARS);
  const cleanOutput = sanitize(output).trim();
  if (!cleanOutput) return cleanError;
  const truncated = cleanOutput.length > FAILURE_OUTPUT_CHARS;
  const tail = cleanOutput.slice(-FAILURE_OUTPUT_CHARS);
  return `${cleanError}\n\nOutput tail:\n${truncated ? "…[truncated]\n" : ""}${tail}`;
}

export class Scheduler {
  private timer?: NodeJS.Timeout;
  private controllers = new Map<number, AbortController>();
  readonly store: ScheduleStore;
  private tasks: TaskStore;
  private runner: TaskRunner;
  private scriptsDir: string;
  private onFailure?: (job: ScheduleJob, error: string) => void | Promise<void>;
  constructor(
    store: ScheduleStore,
    tasks: TaskStore,
    runner: TaskRunner,
    scriptsDir: string,
    onFailure?: (job: ScheduleJob, error: string) => void | Promise<void>,
  ) {
    this.store = store;
    this.tasks = tasks;
    this.runner = runner;
    this.scriptsDir = scriptsDir;
    this.onFailure = onFailure;
  }
  start() {
    const orphaned = this.store.failOrphans("daemon restarted");
    if (orphaned) console.log(`[scheduler] marked ${orphaned} orphaned run(s) failed`);
    this.tick();
    this.timer = setInterval(() => this.tick(), 15_000);
    this.timer.unref();
  }
  shutdown() {
    if (this.timer) clearInterval(this.timer);
    for (const c of this.controllers.values()) c.abort();
  }
  async runNow(id: number) {
    const j = this.store.get(id);
    if (!j) throw new Error("schedule not found");
    return this.launch(j, new Date().toISOString(), true);
  }
  private tick() {
    const now = new Date();
    const minute = new Date(Math.floor(now.getTime() / 60000) * 60000).toISOString();
    for (const j of this.store.list())
      if (j.enabled && cronMatches(parseCron(j.expression), now, j.timezone)) void this.launch(j, minute, false);
    this.reconcile();
  }
  private reconcile() {
    for (const r of this.store.running()) {
      if (!r.task_id) continue;
      const t = this.tasks.get(r.task_id);
      if (t && ["done", "failed", "stopped"].includes(t.status))
        this.store.finish(r.id, t.status === "done" ? "succeeded" : "failed", {
          output: t.result ?? undefined,
          error: t.error ?? (t.status !== "done" ? `task ${t.status}` : undefined),
        });
    }
  }
  private async launch(j: ScheduleJob, scheduledFor: string, manual: boolean) {
    if (!j.allow_overlap && this.store.activeRun(j.id)) return { skipped: "previous run active" };
    const r = this.store.start(
      j.id,
      manual ? `${scheduledFor}#manual-${Date.now()}` : scheduledFor,
      j.kind === "agent" ? "queued" : "running",
    );
    if (!r) return { skipped: "already run" };
    if (j.kind === "agent") {
      try {
        const payload = JSON.parse(j.payload) as { goal?: string; context?: string };
        if (!payload.goal) throw new Error("agent payload requires goal");
        const t = this.tasks.create(j.room_id, payload.goal, payload.context);
        this.store.attachTask(r.id, t.id);
        this.runner.pump();
        return { run: r.id, task: t.id };
      } catch (e) {
        const error = (e as Error).message;
        this.store.finish(r.id, "failed", { error });
        await this.notifyFailure(j, r.id, error);
        throw e;
      }
    }
    void this.runScript(j, r.id);
    return { run: r.id };
  }
  private async runScript(j: ScheduleJob, runId: number) {
    try {
      const p = JSON.parse(j.payload) as { path?: string; args?: string[] };
      if (!p.path || (p.args && !Array.isArray(p.args))) throw new Error("script payload requires path and optional args array");
      const root = await realpath(this.scriptsDir);
      const target = await realpath(isAbsolute(p.path) ? p.path : resolve(root, p.path));
      const rel = relative(root, target);
      if (rel.startsWith("..") || isAbsolute(rel)) throw new Error("script is outside approved scripts directory");
      const ctl = new AbortController();
      this.controllers.set(runId, ctl);
      let output = "";
      const child = spawn(target, (p.args ?? []).map(String), {
        cwd: root,
        shell: false,
        stdio: ["ignore", "pipe", "pipe"],
        signal: ctl.signal,
        env: {
          PATH: process.env.PATH ?? "/usr/bin:/bin",
          HOME: process.env.HOME ?? root,
          ...(process.env.NEOPOKE_HOME ? { NEOPOKE_HOME: process.env.NEOPOKE_HOME } : {}),
          ...(process.env.NEOPOKE_REPO ? { NEOPOKE_REPO: process.env.NEOPOKE_REPO } : {}),
        },
      });
      for (const s of [child.stdout, child.stderr])
        s.on("data", (d) => {
          output = (output + d.toString()).slice(-50000);
        });
      const timeout = setTimeout(() => ctl.abort(), j.timeout_seconds * 1000);
      const result = await new Promise<{ code: number | null; error?: string }>((resolve) => {
        child.once("error", (e) => resolve({ code: null, error: e.message }));
        child.once("close", (code) => resolve({ code }));
      });
      clearTimeout(timeout);
      this.controllers.delete(runId);
      if (result.code === 0) this.store.finish(runId, "succeeded", { exitCode: 0, output });
      else {
        const error = result.error ?? `exited ${result.code}`;
        this.store.finish(runId, "failed", { exitCode: result.code ?? undefined, output, error });
        await this.notifyFailure(j, runId, formatScriptFailure(error, output));
      }
    } catch (e) {
      const error = (e as Error).message;
      this.store.finish(runId, "failed", { error });
      await this.notifyFailure(j, runId, error);
    }
  }
  /** Report the first failure of a streak only. A job that runs every five minutes against
   *  a dead dependency (a revoked Google grant) otherwise posts the same failure a dozen
   *  times an hour until someone disables it, and then nobody remembers to re-enable it. */
  private async notifyFailure(j: ScheduleJob, runId: number, error: string) {
    if (this.store.previousStatus(j.id, runId) === "failed") return;
    await this.onFailure?.(j, `${error}\n\n(Further failures of this job are not reported until it succeeds again; see its run history.)`);
  }
}
