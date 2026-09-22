import test from "node:test";
import assert from "node:assert/strict";
import { NoticeQueue } from "../src/daemon/notices.ts";

const ROOM = "!r:test";

test("a room with no notices adds nothing to the prompt", () => {
  assert.equal(new NoticeQueue().take(ROOM), "");
});

test("notices are handed over once, then forgotten", () => {
  const q = new NoticeQueue();
  q.push(ROOM, "⏰ in 25 min: CS 240: Assignment 1 due");
  const block = q.take(ROOM);
  assert.match(block, /Assignment 1 due/);
  assert.match(block, /If he refers to one/);
  assert.equal(q.take(ROOM), "", "a second turn must not repeat them");
});

test("rooms do not see each other's notices", () => {
  const q = new NoticeQueue();
  q.push(ROOM, "for this room");
  q.push("!other:test", "for the other room");
  assert.match(q.take(ROOM), /for this room/);
  assert.doesNotMatch(q.take("!other:test"), /for this room/);
});

const noticeLines = (block: string) => block.split("\n").filter((l) => l.startsWith("- "));

test("only the most recent notices are kept", () => {
  const q = new NoticeQueue(3);
  for (const n of ["first one", "two", "three", "four"]) q.push(ROOM, n);
  const lines = noticeLines(q.take(ROOM));
  assert.equal(lines.length, 3);
  assert.ok(!lines.some((l) => l.endsWith("first one")), "the oldest notice should have been dropped");
  assert.ok(lines.some((l) => l.endsWith("four")));
});

test("a long multi-line notice is flattened and truncated", () => {
  const q = new NoticeQueue();
  q.push(ROOM, "line one\n\nline two " + "x".repeat(500));
  const line = noticeLines(q.take(ROOM))[0]!;
  assert.doesNotMatch(line.slice(2), /\n/);
  assert.ok(line.length < 330, `expected truncation, got ${line.length}`);
});
