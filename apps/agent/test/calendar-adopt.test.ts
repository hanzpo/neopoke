import { test } from "node:test";
import assert from "node:assert/strict";
import { normalizeSummary } from "../src/google/calendar.ts";

test("titles that mean the same deadline normalize the same", () => {
  const canonical = normalizeSummary("CS 240: Assignment 1 due");
  assert.equal(normalizeSummary("cs240 assignment 1"), canonical);
  assert.equal(normalizeSummary("CS240 - Assignment 1 DUE"), canonical);
  assert.equal(normalizeSummary("  CS 240   Assignment  1  "), canonical);
});

test("different deadlines stay different", () => {
  const a1 = normalizeSummary("CS 240: Assignment 1 due");
  assert.notEqual(normalizeSummary("CS 240: Assignment 2 due"), a1);
  assert.notEqual(normalizeSummary("CS 241: Assignment 1 due"), a1);
  assert.notEqual(normalizeSummary("CS 240: Midterm Exam"), a1);
});
