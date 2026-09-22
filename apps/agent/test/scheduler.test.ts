import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { spawn } from "node:child_process";
import { cronMatches, parseCron, validateTimezone } from "../src/scheduler/cron.ts";
import { ScheduleStore, RUN_HISTORY_KEPT } from "../src/scheduler/store.ts";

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

test("store waits for a concurrent SQLite writer", async () => {
  const path = join(mkdtempSync(join(tmpdir(), "neo-schedule-lock-")), "db.sqlite");
  new ScheduleStore(path).close();
  const holder = spawn(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `import { DatabaseSync } from "node:sqlite";
     const db = new DatabaseSync(process.argv[1]);
     db.exec("begin exclusive");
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
  const store = new ScheduleStore(path);
  assert.ok(Date.now() - started >= 150);
  store.close();
  await exited;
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
