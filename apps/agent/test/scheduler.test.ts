import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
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
