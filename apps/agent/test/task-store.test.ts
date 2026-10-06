import { test } from "node:test";
import assert from "node:assert/strict";
import { TaskStore, isActive } from "../src/tasks/store.ts";

test("create, list, status transitions, events", () => {
  const s = new TaskStore(":memory:");
  const t = s.create("!room", "do the thing", "some context");
  assert.equal(t.status, "queued");
  assert.equal(s.list("!room", true).length, 1);
  assert.equal(s.nextQueued()?.id, t.id);

  s.setStatus(t.id, "running");
  assert.equal(s.countRunning(), 1);
  assert.ok(s.get(t.id)!.started_at);
  s.progress(t.id, "using bash");
  assert.equal(s.get(t.id)!.progress, "using bash");

  s.setStatus(t.id, "done", { result: "did it" });
  const done = s.get(t.id)!;
  assert.equal(done.result, "did it");
  assert.ok(done.finished_at);
  assert.equal(isActive(done), false);
  assert.equal(s.list("!room", true).length, 0);
  assert.deepEqual(
    s.events(t.id).map((e) => e.kind),
    ["status", "status", "progress", "status"],
  );
  s.close();
});

test("failOrphans marks running/blocked as failed", () => {
  const s = new TaskStore(":memory:");
  const a = s.create("!r", "a");
  const b = s.create("!r", "b");
  const c = s.create("!r", "c");
  s.setStatus(a.id, "running");
  s.setStatus(b.id, "blocked");
  assert.equal(s.failOrphans("daemon restarted"), 2);
  assert.equal(s.get(a.id)!.status, "failed");
  assert.equal(s.get(b.id)!.error, "daemon restarted");
  assert.equal(s.get(c.id)!.status, "queued");
  s.close();
});

test("worker transcript log: append and read back in order", () => {
  const s = new TaskStore(":memory:");
  const t = s.create("!room", "find the due date");
  s.appendLog(t.id, { role: "user", kind: "text", text: "find the due date" });
  s.appendLog(t.id, { role: "assistant", kind: "tool", text: 'fetch_as_hanz {"url":"x"}' });
  s.appendLog(t.id, { role: "assistant", kind: "text", text: "Friday." });
  assert.deepEqual(
    s.log(t.id).map((e) => [e.role, e.kind]),
    [
      ["user", "text"],
      ["assistant", "tool"],
      ["assistant", "text"],
    ],
  );
  assert.equal(s.log(t.id, 1)[0]!.text, "Friday.", "limit keeps the newest");
  s.close();
});

test("hiding: only finished tasks, one at a time or all at once", () => {
  const s = new TaskStore(":memory:");
  const live = s.create("!r", "running");
  s.setStatus(live.id, "running");
  const done = s.create("!r", "done");
  s.setStatus(done.id, "done");
  const failed = s.create("!r", "failed", undefined, { kind: "durable" });
  s.setStatus(failed.id, "failed");
  assert.equal(s.setHidden(live.id, true), false, "a running task cannot be hidden");
  assert.equal(s.setHidden(done.id, true), true);
  assert.equal(s.get(done.id)!.hidden, 1);
  assert.equal(s.setHidden(done.id, false), true);
  assert.equal(s.hideFinished("durable"), 1);
  assert.equal(s.get(failed.id)!.hidden, 1);
  assert.equal(s.get(done.id)!.hidden, 0, "kind filter respected");
  assert.equal(s.hideFinished(), 1);
  s.close();
});
