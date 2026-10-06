// Task table on node:sqlite. One row per background job a worker runs.
import type { DatabaseSync } from "node:sqlite";
import { openDb } from "../lib/db.ts";

/** awaiting: a durable task whose Claude finished its turn; the window waits for more
 *  instructions until Hanz marks it done. */
export type TaskStatus = "queued" | "running" | "blocked" | "awaiting" | "done" | "failed" | "stopped";
/** ephemeral: a headless pi worker on a cheap model. durable: Claude Code in a tmux window. */
export type TaskKind = "ephemeral" | "durable";
export type TaskHost = "ec2" | "mac";

export interface Task {
  id: number;
  room_id: string;
  goal: string;
  context: string | null;
  status: TaskStatus;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
  result: string | null;
  error: string | null;
  /** last progress line, for status queries */
  progress: string | null;
  kind: TaskKind;
  /** durable only: where the tmux window lives */
  host: TaskHost | null;
  /** durable only: tmux target of the task's window, e.g. "neo:task-42" */
  tmux: string | null;
  /** durable only: working directory Claude runs in */
  cwd: string | null;
  /** durable only: Claude Code's session id and transcript, from its SessionStart hook */
  claude_session: string | null;
  transcript: string | null;
  /** durable only: per-task secret the task's hooks present to the API */
  hook_token: string | null;
  /** durable only: when a hook last reported in */
  last_hook_at: string | null;
  /** 1 when Hanz hid it from the board (finished tasks only) */
  hidden: number;
  /** short title for cards: Claude's own for durable tasks, else from the cheap model */
  title: string | null;
}

export interface LogEntry {
  ts: string;
  role: "user" | "assistant";
  kind: "text" | "tool" | "result" | "thinking";
  text: string;
}

export interface CreateOptions {
  kind?: TaskKind;
  host?: TaskHost;
  cwd?: string;
}

/** Columns added after the table first shipped; added in place on open. */
const LATER_COLUMNS: Record<string, string> = {
  kind: "text not null default 'ephemeral'",
  host: "text",
  tmux: "text",
  cwd: "text",
  claude_session: "text",
  transcript: "text",
  hook_token: "text",
  last_hook_at: "text",
  hidden: "integer not null default 0",
  title: "text",
};

export interface TaskEvent {
  id: number;
  task_id: number;
  ts: string;
  kind: "progress" | "tool" | "steer" | "status" | "message";
  text: string;
}

const ACTIVE: TaskStatus[] = ["queued", "running", "blocked", "awaiting"];

export class TaskStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = openDb(path);
    this.db.exec(`
      create table if not exists tasks (
        id integer primary key autoincrement,
        room_id text not null,
        goal text not null,
        context text,
        status text not null default 'queued',
        created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        started_at text,
        finished_at text,
        result text,
        error text,
        progress text
      );
      create table if not exists task_events (
        id integer primary key autoincrement,
        task_id integer not null references tasks(id),
        ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        kind text not null,
        text text not null
      );
      create index if not exists tasks_room_status on tasks(room_id, status);
      create table if not exists task_log (
        id integer primary key autoincrement,
        task_id integer not null references tasks(id),
        ts text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        role text not null,
        kind text not null,
        text text not null
      );
      create index if not exists task_log_task on task_log(task_id, id);
    `);
    const cols = (this.db.prepare("pragma table_info(tasks)").all() as { name: string }[]).map((c) => c.name);
    for (const [c, def] of Object.entries(LATER_COLUMNS)) if (!cols.includes(c)) this.db.exec(`alter table tasks add column ${c} ${def}`);
  }

  create(roomId: string, goal: string, context?: string, opts: CreateOptions = {}): Task {
    const kind = opts.kind ?? "ephemeral";
    const r = this.db
      .prepare("insert into tasks (room_id, goal, context, kind, host, cwd) values (?, ?, ?, ?, ?, ?) returning *")
      .get(roomId, goal, context ?? null, kind, kind === "durable" ? (opts.host ?? "ec2") : null, opts.cwd ?? null) as unknown as Task;
    this.event(r.id, "status", kind === "durable" ? `queued (durable, ${r.host})` : "queued");
    return r;
  }

  /** Durable-task bookkeeping: tmux target, Claude session, hook token, last hook time. */
  setDurable(id: number, fields: Partial<Pick<Task, "tmux" | "claude_session" | "transcript" | "hook_token" | "last_hook_at" | "cwd">>) {
    const keys = Object.keys(fields) as (keyof typeof fields)[];
    if (!keys.length) return;
    this.db
      .prepare(`update tasks set ${keys.map((k) => `${k} = ?`).join(", ")} where id = ?`)
      .run(...keys.map((k) => fields[k] ?? null), id);
  }

  get(id: number): Task | undefined {
    return this.db.prepare("select * from tasks where id = ?").get(id) as unknown as Task | undefined;
  }

  list(roomId?: string, activeOnly = false): Task[] {
    const where: string[] = [];
    const args: (string | number)[] = [];
    if (roomId) {
      where.push("room_id = ?");
      args.push(roomId);
    }
    if (activeOnly) where.push(`status in (${ACTIVE.map((s) => `'${s}'`).join(",")})`);
    const sql = `select * from tasks ${where.length ? "where " + where.join(" and ") : ""} order by id desc limit 50`;
    return this.db.prepare(sql).all(...args) as unknown as Task[];
  }

  /** Set a task's title. `onlyIfEmpty` keeps a title that arrived meanwhile (Claude's wins). */
  setTitle(id: number, title: string, onlyIfEmpty = false) {
    this.db.prepare(`update tasks set title = ? where id = ?${onlyIfEmpty ? " and title is null" : ""}`).run(title.slice(0, 120), id);
  }

  /** Recent tasks still without a title, newest first. */
  untitled(limit = 20): Task[] {
    return this.db.prepare("select * from tasks where title is null order by id desc limit ?").all(limit) as unknown as Task[];
  }

  /** Hide or show a finished task on the board. Live tasks are never hidden. */
  setHidden(id: number, hidden: boolean): boolean {
    const r = this.db.prepare("update tasks set hidden = ? where id = ? and status in ('done','failed','stopped')").run(hidden ? 1 : 0, id);
    return Number(r.changes) > 0;
  }

  /** Hide every finished task (optionally of one kind). Returns how many were hidden. */
  hideFinished(kind?: TaskKind): number {
    const r = this.db
      .prepare(`update tasks set hidden = 1 where hidden = 0 and status in ('done','failed','stopped')${kind ? " and kind = ?" : ""}`)
      .run(...(kind ? [kind] : []));
    return Number(r.changes);
  }

  /** Newest first, every room and status: the board's view. */
  recent(limit = 150): Task[] {
    return this.db.prepare("select * from tasks order by id desc limit ?").all(limit) as unknown as Task[];
  }

  nextQueued(kind: TaskKind = "ephemeral"): Task | undefined {
    return this.db.prepare("select * from tasks where status = 'queued' and kind = ? order by id asc limit 1").get(kind) as unknown as
      Task | undefined;
  }

  /** All queued tasks of a kind, oldest first. */
  queued(kind: TaskKind): Task[] {
    return this.db.prepare("select * from tasks where status = 'queued' and kind = ? order by id asc").all(kind) as unknown as Task[];
  }

  /** Durable tasks with a live window (running or blocked, or done but not closed). */
  liveDurable(): Task[] {
    return this.db
      .prepare(
        "select * from tasks where kind = 'durable' and tmux is not null and status in ('running','blocked','awaiting','done') order by id",
      )
      .all() as unknown as Task[];
  }

  countRunning(kind: TaskKind = "ephemeral"): number {
    return (this.db.prepare("select count(*) as c from tasks where status = 'running' and kind = ?").get(kind) as { c: number }).c;
  }

  setStatus(id: number, status: TaskStatus, fields: Partial<Pick<Task, "result" | "error" | "progress">> = {}) {
    const stamp =
      status === "running"
        ? ", started_at = coalesce(started_at, strftime('%Y-%m-%dT%H:%M:%fZ','now'))"
        : ["done", "failed", "stopped"].includes(status)
          ? ", finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')"
          : "";
    this.db
      .prepare(
        `update tasks set status = ?, result = coalesce(?, result), error = coalesce(?, error), progress = coalesce(?, progress)${stamp} where id = ?`,
      )
      .run(status, fields.result ?? null, fields.error ?? null, fields.progress ?? null, id);
    this.event(id, "status", status + (fields.error ? `: ${fields.error}` : ""));
  }

  progress(id: number, text: string) {
    this.db.prepare("update tasks set progress = ? where id = ?").run(text, id);
    this.event(id, "progress", text);
  }

  event(taskId: number, kind: TaskEvent["kind"], text: string) {
    this.db.prepare("insert into task_events (task_id, kind, text) values (?, ?, ?)").run(taskId, kind, text.slice(0, 2000));
  }

  /** A worker's conversation, entry by entry (durable tasks read Claude's transcript instead). */
  appendLog(taskId: number, e: Omit<LogEntry, "ts">) {
    this.db
      .prepare("insert into task_log (task_id, role, kind, text) values (?, ?, ?, ?)")
      .run(taskId, e.role, e.kind, e.text.slice(0, 20_000));
  }

  log(taskId: number, limit = 400): LogEntry[] {
    return (
      this.db
        .prepare("select ts, role, kind, text from task_log where task_id = ? order by id desc limit ?")
        .all(taskId, limit) as unknown as LogEntry[]
    ).reverse();
  }

  events(taskId: number, limit = 30): TaskEvent[] {
    return this.db
      .prepare("select * from task_events where task_id = ? order by id desc limit ?")
      .all(taskId, limit)
      .reverse() as unknown as TaskEvent[];
  }

  /** On daemon restart, any ephemeral worker that was running is orphaned. Durable tasks
   *  live in tmux and outlive the daemon; the durable controller re-adopts them. */
  failOrphans(reason: string): number {
    const r = this.db
      .prepare(
        "update tasks set status = 'failed', error = ?, finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where status in ('running','blocked') and kind = 'ephemeral'",
      )
      .run(reason);
    return Number(r.changes);
  }

  close() {
    this.db.close();
  }
}

export function isActive(t: Task): boolean {
  return ACTIVE.includes(t.status);
}
