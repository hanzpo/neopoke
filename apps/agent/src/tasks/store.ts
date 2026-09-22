// Task table on node:sqlite. One row per background job a worker runs.
import { DatabaseSync } from "node:sqlite";

export type TaskStatus = "queued" | "running" | "blocked" | "done" | "failed" | "stopped";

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
}

export interface TaskEvent {
  id: number;
  task_id: number;
  ts: string;
  kind: "progress" | "tool" | "steer" | "status" | "message";
  text: string;
}

const ACTIVE: TaskStatus[] = ["queued", "running", "blocked"];

export class TaskStore {
  private db: DatabaseSync;

  constructor(path: string) {
    this.db = new DatabaseSync(path);
    this.db.exec(`
      pragma busy_timeout = 5000;
      pragma journal_mode = wal;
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
    `);
  }

  create(roomId: string, goal: string, context?: string): Task {
    const r = this.db
      .prepare("insert into tasks (room_id, goal, context) values (?, ?, ?) returning *")
      .get(roomId, goal, context ?? null) as unknown as Task;
    this.event(r.id, "status", "queued");
    return r;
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

  nextQueued(): Task | undefined {
    return this.db.prepare("select * from tasks where status = 'queued' order by id asc limit 1").get() as unknown as Task | undefined;
  }

  countRunning(): number {
    return (this.db.prepare("select count(*) as c from tasks where status = 'running'").get() as { c: number }).c;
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

  events(taskId: number, limit = 30): TaskEvent[] {
    return this.db
      .prepare("select * from task_events where task_id = ? order by id desc limit ?")
      .all(taskId, limit)
      .reverse() as unknown as TaskEvent[];
  }

  /** On daemon restart, anything that was running is orphaned. */
  failOrphans(reason: string): number {
    const r = this.db
      .prepare(
        "update tasks set status = 'failed', error = ?, finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where status in ('running','blocked')",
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
