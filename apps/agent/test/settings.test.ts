import { test } from "node:test";
import assert from "node:assert/strict";
import { SettingsStore, SETTINGS } from "../src/settings/store.ts";
import { toFtsQuery } from "../src/lib/fts.ts";

test("defaults, set with coercion, reset, list", () => {
  const s = new SettingsStore(":memory:");
  assert.equal(s.get("d2l.remind_hours"), 36);
  assert.equal(s.set("d2l.remind_hours", "48"), 48);
  assert.equal(s.get("d2l.remind_hours"), 48);
  assert.deepEqual(s.set("d2l.courses", "ECON 371, STAT 231,, CS 240"), ["ECON 371", "STAT 231", "CS 240"]);
  assert.throws(() => s.set("d2l.remind_hours", "lots"), /number/);
  assert.throws(() => s.set("workers.max_concurrent", 99), />= |<= /);
  s.set("custom.flag", { any: "thing" });
  const list = s.list();
  assert.equal(list.find((x) => x.key === "d2l.remind_hours")!.overridden, true);
  assert.equal(list.find((x) => x.key === "memory.recall_max")!.overridden, false);
  assert.equal(list.find((x) => x.key === "custom.flag")!.description, "(not in the catalogue)");
  assert.equal(s.reset("d2l.remind_hours"), true);
  assert.equal(s.get("d2l.remind_hours"), SETTINGS["d2l.remind_hours"]!.default);
  s.close();
});

test("shared fts query builder", () => {
  assert.equal(toFtsQuery("what did we say about litestream last week"), '"litestream"');
  assert.equal(toFtsQuery("the and for"), "");
});
