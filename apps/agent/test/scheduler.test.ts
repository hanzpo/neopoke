import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { spawn } from "node:child_process";
import { cronMatches, parseCron, validateTimezone } from "../src/scheduler/cron.ts";
import { ScheduleStore } from "../src/scheduler/store.ts";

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
