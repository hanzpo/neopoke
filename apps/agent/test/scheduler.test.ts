import test from "node:test";
import assert from "node:assert/strict";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { spawn } from "node:child_process";
import { cronMatches, parseCron, validateTimezone } from "../src/scheduler/cron.ts";
import { ScheduleStore, RUN_HISTORY_KEPT, type ScheduleRun } from "../src/scheduler/store.ts";
import { formatScriptFailure, Scheduler } from "../src/scheduler/service.ts";
import { formatScheduleHistory } from "../src/scheduler/history.ts";
import { TaskStore } from "../src/tasks/store.ts";
import type { TaskRunner } from "../src/tasks/runner.ts";

test("cron parses ranges, steps, names and timezone", () => {
  const spec = parseCron("*/15 9-17 * jan,mar mon-fri");
  assert.equal(cronMatches(spec, new Date("2025-01-06T14:30:00Z"), "America/Toronto"), true);
  assert.equal(cronMatches(spec, new Date("2025-01-06T14:31:00Z"), "America/Toronto"), false);
  assert.throws(() => parseCron("* * *"));
  assert.throws(() => validateTimezone("Mars/Olympus"));
});

test("store persists jobs, prevents duplicate scheduled runs, and controls overlap", () => {
  const path = join(mkdtempSync(join(tmpdir(), "neo-schedule-")), "db.sqlite");
  let s = new ScheduleStore(path);
  const j = s.add({ name: "daily", expression: "0 9 * * *", timezone: "UTC", kind: "agent", payload: '{"goal":"work"}', roomId: "!r" });
  assert.equal(s.list().length, 1);
  const r = s.start(j.id, "2025-01-01T09:00:00.000Z", "queued")!;
  assert.equal(s.start(j.id, "2025-01-01T09:00:00.000Z"), undefined);
  assert.equal(s.activeRun(j.id), true);
  s.finish(r.id, "succeeded");
  s.close();
  s = new ScheduleStore(path);
  assert.equal(s.list()[0]!.name, "daily");
  assert.equal(s.history(j.id)[0]!.status, "succeeded");
  assert.equal(s.enable(j.id, false), true);
  assert.equal(s.remove(j.id), true);
  s.close();
});

test("a write waits for a concurrent writer instead of failing", async () => {
  // Every process on the box writes the same file, so the losing writer has to wait for
  // the lock rather than throw SQLITE_BUSY. (Opening is not enough to show this: under
  // WAL a reader never blocks, so the contention has to be a real write.)
  const path = join(mkdtempSync(join(tmpdir(), "neo-schedule-lock-")), "db.sqlite");
  const store = new ScheduleStore(path);
  const holder = spawn(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `import { DatabaseSync } from "node:sqlite";
     const db = new DatabaseSync(process.argv[1]);
     db.exec("begin immediate");
     db.exec("create table if not exists lock_probe (id integer primary key)");
     console.log("locked");
     setTimeout(() => { db.exec("commit"); db.close(); }, 250);`,
      path,
    ],
    { stdio: ["ignore", "pipe", "inherit"] },
  );
  const exited = new Promise<void>((resolve, reject) => {
    holder.once("error", reject);
    holder.once("exit", (code) => (code === 0 ? resolve() : reject(new Error(`lock holder exited ${code}`))));
  });
  await new Promise<void>((resolve, reject) => {
    holder.once("error", reject);
    holder.stdout!.once("data", () => resolve());
  });

  const started = Date.now();
  const job = store.add({
    name: "waits",
    expression: "*/5 * * * *",
    timezone: "UTC",
    kind: "script",
    payload: JSON.stringify({ path: "x" }),
    roomId: "!r:t",
  });
  const waited = Date.now() - started;
  assert.ok(job.id > 0, "the write must succeed, not throw SQLITE_BUSY");
  assert.ok(waited >= 150, `expected the write to wait for the other writer, waited ${waited}ms`);
  store.close();
  await exited;
});

test("failed script runs capture stdout and stderr in schedule history", async () => {
  const dir = mkdtempSync(join(tmpdir(), "neo-schedule-output-"));
  const script = join(dir, "fail.sh");
  writeFileSync(script, "#!/bin/sh\necho useful-stdout\necho useful-stderr >&2\nexit 7\n");
  chmodSync(script, 0o700);
  const db = join(dir, "db.sqlite");
  const store = new ScheduleStore(db);
  const tasks = new TaskStore(db);
  let failureNotice = "";
  const scheduler = new Scheduler(store, tasks, { pump() {} } as TaskRunner, dir, (_job, error) => {
    failureNotice = error;
  });
  const job = store.add({
    name: "observable-failure",
    expression: "*/5 * * * *",
    timezone: "UTC",
    kind: "script",
    payload: JSON.stringify({ path: "fail.sh" }),
    roomId: "!r:t",
  });
  await scheduler.runNow(job.id);
  for (let i = 0; i < 100 && store.history(job.id)[0]?.status === "running"; i++) await new Promise((resolve) => setTimeout(resolve, 10));

  const run = store.history(job.id)[0]!;
  assert.equal(run.status, "failed");
  assert.equal(run.exit_code, 7);
  assert.match(run.output!, /useful-stdout/);
  assert.match(run.output!, /useful-stderr/);
  assert.match(failureNotice, /^exited 7\n\nOutput tail:/);
  assert.match(failureNotice, /useful-stdout/);
  assert.match(failureNotice, /useful-stderr/);
  const display = formatScheduleHistory([run]);
  assert.match(display, /output \(stdout\/stderr\):/);
  assert.match(display, /useful-stderr/);
  scheduler.shutdown();
  tasks.close();
  store.close();
});

test("a failing job is reported once per streak, again after it recovers", async () => {
  const dir = mkdtempSync(join(tmpdir(), "neo-schedule-streak-"));
  const script = join(dir, "flaky.sh");
  const flag = join(dir, "ok");
  writeFileSync(script, `#!/bin/sh\n[ -e ${flag} ] && exit 0\nexit 1\n`);
  chmodSync(script, 0o700);
  const db = join(dir, "db.sqlite");
  const store = new ScheduleStore(db);
  const tasks = new TaskStore(db);
  const notices: string[] = [];
  const scheduler = new Scheduler(store, tasks, { pump() {} } as TaskRunner, dir, (_job, error) => {
    notices.push(error);
  });
  const job = store.add({
    name: "flaky",
    expression: "*/5 * * * *",
    timezone: "UTC",
    kind: "script",
    payload: JSON.stringify({ path: "flaky.sh" }),
    roomId: "!r:t",
  });
  const runOnce = async () => {
    await scheduler.runNow(job.id);
    for (let i = 0; i < 100 && store.history(job.id)[0]?.status === "running"; i++) await new Promise((resolve) => setTimeout(resolve, 10));
  };
  await runOnce();
  await runOnce();
  await runOnce();
  assert.equal(notices.length, 1);
  assert.match(notices[0]!, /not reported until it succeeds/);
  writeFileSync(flag, "");
  await runOnce();
  rmSync(flag);
  await runOnce();
  assert.equal(notices.length, 2);
  scheduler.shutdown();
  tasks.close();
  store.close();
});

test("script failure notifications bound and sanitize the output tail", () => {
  const notice = formatScriptFailure(
    "exited 1",
    `old-marker${"x".repeat(3000)}\nAuthorization: Bearer secret-token\naccess_token=also-secret\ntail-marker`,
  );
  assert.ok(notice.length < 2600);
  assert.doesNotMatch(notice, /old-marker|secret-token|also-secret/);
  assert.match(notice, /Authorization: \[REDACTED\]/);
  assert.match(notice, /access_token=\[REDACTED\]/);
  assert.match(notice, /tail-marker/);
});

test("schedule history display bounds captured output", () => {
  const run = {
    id: 1,
    status: "failed",
    scheduled_for: "2026-09-24T01:00:00Z",
    error: "exited 1",
    output: `old-marker${"x".repeat(20_000)}tail-marker`,
  } as ScheduleRun;
  const display = formatScheduleHistory([run]);
  assert.ok(display.length <= 12_000);
  assert.doesNotMatch(display, /old-marker/);
  assert.match(display, /tail-marker/);
});

test("finished runs are pruned so the history cannot grow without end", () => {
  const store = new ScheduleStore(":memory:");
  const job = store.add({
    name: "noisy",
    expression: "*/5 * * * *",
    timezone: "UTC",
    kind: "script",
    payload: JSON.stringify({ path: "x" }),
    roomId: "!r:t",
  });
  for (let i = 0; i < RUN_HISTORY_KEPT + 20; i++) {
    const run = store.start(job.id, `2026-01-01T00:${String(i).padStart(2, "0")}:00Z`);
    store.finish(run!.id, "succeeded", { output: "x".repeat(1000) });
  }
  assert.equal(store.history(job.id, 1000).length, RUN_HISTORY_KEPT);
  // the newest run survives, the oldest is gone
  const newest = store.history(job.id, 1)[0]!;
  assert.match(newest.scheduled_for, /00:69:00Z|00:6[0-9]:00Z/);
});
