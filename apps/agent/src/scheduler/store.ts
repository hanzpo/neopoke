import type { DatabaseSync } from "node:sqlite";
import { openDb } from "../lib/db.ts";
import { parseCron, validateTimezone } from "./cron.ts";

export type JobKind = "script" | "agent";
export interface ScheduleJob {
  id: number;
  name: string;
  expression: string;
  timezone: string;
  kind: JobKind;
  payload: string;
  room_id: string;
  enabled: number;
  allow_overlap: number;
  timeout_seconds: number;
  created_at: string;
  updated_at: string;
}
export interface ScheduleRun {
  id: number;
  job_id: number;
  scheduled_for: string;
  started_at: string;
  finished_at: string | null;
  status: string;
  task_id: number | null;
  exit_code: number | null;
  output: string | null;
  error: string | null;
}
export interface NewJob {
  name: string;
  expression: string;
  timezone: string;
  kind: JobKind;
  payload: string;
  roomId: string;
  enabled?: boolean;
  allowOverlap?: boolean;
  timeoutSeconds?: number;
}

/** Runs kept per job; older ones are pruned as each run finishes. */
export const RUN_HISTORY_KEPT = 50;

export class ScheduleStore {
  private db: DatabaseSync;
  constructor(path: string) {
    const db = (this.db = openDb(path));
    db.exec(`
    create table if not exists schedule_jobs (id integer primary key autoincrement, name text not null unique, expression text not null, timezone text not null, kind text not null check(kind in ('script','agent')), payload text not null, room_id text not null, enabled integer not null default 1, allow_overlap integer not null default 0, timeout_seconds integer not null default 1800, created_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')), updated_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')));
    create table if not exists schedule_runs (id integer primary key autoincrement, job_id integer not null references schedule_jobs(id) on delete cascade, scheduled_for text not null, started_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')), finished_at text, status text not null, task_id integer, exit_code integer, output text, error text, unique(job_id, scheduled_for));
    create index if not exists schedule_runs_job on schedule_runs(job_id,id desc);
  `);
  }
  add(j: NewJob): ScheduleJob {
    parseCron(j.expression);
    validateTimezone(j.timezone);
    if (!j.name.trim() || !j.payload.trim() || !j.roomId.trim()) throw new Error("name, payload and roomId required");
    const timeout = j.timeoutSeconds ?? 1800;
    if (!Number.isInteger(timeout) || timeout < 1 || timeout > 86400) throw new Error("timeoutSeconds must be 1..86400");
    return this.db
      .prepare(
        "insert into schedule_jobs(name,expression,timezone,kind,payload,room_id,enabled,allow_overlap,timeout_seconds) values(?,?,?,?,?,?,?,?,?) returning *",
      )
      .get(
        j.name.trim(),
        j.expression.trim(),
        j.timezone,
        j.kind,
        j.payload,
        j.roomId,
        j.enabled === false ? 0 : 1,
        j.allowOverlap ? 1 : 0,
        timeout,
      ) as unknown as ScheduleJob;
  }
  list(): ScheduleJob[] {
    return this.db.prepare("select * from schedule_jobs order by id").all() as unknown as ScheduleJob[];
  }
  get(id: number): ScheduleJob | undefined {
    return this.db.prepare("select * from schedule_jobs where id=?").get(id) as unknown as ScheduleJob | undefined;
  }
  enable(id: number, enabled: boolean): boolean {
    return (
      Number(
        this.db
          .prepare("update schedule_jobs set enabled=?,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') where id=?")
          .run(enabled ? 1 : 0, id).changes,
      ) > 0
    );
  }
  remove(id: number): boolean {
    return Number(this.db.prepare("delete from schedule_jobs where id=?").run(id).changes) > 0;
  }
  activeRun(id: number): boolean {
    return !!this.db.prepare("select 1 from schedule_runs where job_id=? and status in ('running','queued') limit 1").get(id);
  }
  start(jobId: number, scheduledFor: string, status = "running"): ScheduleRun | undefined {
    return this.db
      .prepare("insert or ignore into schedule_runs(job_id,scheduled_for,status) values(?,?,?) returning *")
      .get(jobId, scheduledFor, status) as unknown as ScheduleRun | undefined;
  }
  attachTask(id: number, taskId: number) {
    this.db.prepare("update schedule_runs set task_id=? where id=?").run(taskId, id);
  }
  finish(id: number, status: string, fields: { exitCode?: number; output?: string; error?: string } = {}) {
    this.db
      .prepare("update schedule_runs set status=?,finished_at=strftime('%Y-%m-%dT%H:%M:%fZ','now'),exit_code=?,output=?,error=? where id=?")
      .run(status, fields.exitCode ?? null, fields.output?.slice(-50000) ?? null, fields.error?.slice(-4000) ?? null, id);
    const job = this.db.prepare("select job_id from schedule_runs where id=?").get(id) as { job_id: number } | undefined;
    if (job) this.prune(job.job_id);
  }

  /** Keep the recent history of a job and drop the rest. Jobs run every few minutes and
   *  each row carries its full output, so without this the table grows without end. */
  prune(jobId: number, keep = RUN_HISTORY_KEPT): number {
    const { changes } = this.db
      .prepare(
        "delete from schedule_runs where job_id=? and id not in (select id from schedule_runs where job_id=? order by id desc limit ?)",
      )
      .run(jobId, jobId, keep);
    return Number(changes);
  }
  /** Status of the job's last finished run before `runId`, if any. */
  previousStatus(jobId: number, runId: number): string | undefined {
    const r = this.db
      .prepare("select status from schedule_runs where job_id=? and id<? and status not in ('running','queued') order by id desc limit 1")
      .get(jobId, runId) as { status: string } | undefined;
    return r?.status;
  }
  running(): ScheduleRun[] {
    return this.db.prepare("select * from schedule_runs where status in ('running','queued')").all() as unknown as ScheduleRun[];
  }
  failOrphans(reason: string): number {
    return Number(
      this.db
        .prepare(
          "update schedule_runs set status='failed',error=?,finished_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') where status in ('running','queued')",
        )
        .run(reason).changes,
    );
  }
  history(jobId?: number, limit = RUN_HISTORY_KEPT): ScheduleRun[] {
    return (jobId
      ? this.db.prepare("select * from schedule_runs where job_id=? order by id desc limit ?").all(jobId, limit)
      : this.db.prepare("select * from schedule_runs order by id desc limit ?").all(limit)) as unknown as ScheduleRun[];
  }
  close() {
    this.db.close();
  }
}
