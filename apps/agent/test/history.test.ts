import { test } from "node:test";
import assert from "node:assert/strict";
import { HistoryStore } from "../src/history/store.ts";
import { toFtsQuery } from "../src/lib/fts.ts";

test("turns: add, search with neighbours, thread isolation", () => {
  const h = new HistoryStore(":memory:");
  h.add("!r", "t1", "user", "should we use postgres or sqlite for neopoke?");
  h.add("!r", "t1", "assistant", "sqlite until it hurts; one file, litestream to s3.");
  h.add("!r", "t1", "user", "ok sqlite it is");
  h.add("!r", "t2", "user", "what's for dinner");
  h.add("!r", "t2", "worker", "Created hello.txt containing hi.", 4);
  assert.equal(h.count(), 5);
  const hits = h.search("did we decide on a database? postgres sqlite");
  assert.ok(hits.length >= 2);
  const first = hits.find((x) => x.text.startsWith("sqlite until"))!;
  assert.equal(first.before[0]!.text, "should we use postgres or sqlite for neopoke?");
  assert.equal(first.after[0]!.text, "ok sqlite it is");
  assert.ok(hits.every((x) => x.thread === "t1"));
  const w = h.search("hello.txt")[0]!;
  assert.equal(w.role, "worker");
  assert.equal(w.task_id, 4);
  assert.equal(w.before.length, 1); // only same-thread neighbours
  h.close();
});

test("turns keep the ids of pictures sent with them", () => {
  const h = new HistoryStore(":memory:");
  h.add("!r", "t1", "user", "", undefined, ["a.png", "b.jpg"]);
  h.add("!r", "t1", "assistant", "nice cat");
  const [pic, reply] = h.chatTurns("!r");
  assert.deepEqual(JSON.parse(pic!.media!), ["a.png", "b.jpg"]);
  assert.equal(reply!.media, null);
  h.close();
});

test("history query drops chatter words", () => {
  assert.equal(toFtsQuery("what did we say about litestream last week"), '"litestream"');
});

test("roomTurns: Hanz's and neo's messages in one room, oldest first", () => {
  const s = new HistoryStore(":memory:");
  s.add("!a", "t", "user", "hi");
  s.add("!a", "t", "system", "[system] internal");
  s.add("!b", "t", "user", "other room");
  s.add("!a", "t", "assistant", "hello");
  assert.deepEqual(
    s.roomTurns("!a").map((t) => [t.role, t.text]),
    [
      ["user", "hi"],
      ["assistant", "hello"],
    ],
  );
});
