import { test } from "node:test";
import assert from "node:assert/strict";
import { idleDecision, topicDecision, pushTurn, DEFAULT_POLICY } from "../src/daemon/session-policy.ts";

const answers = (newTask: number, needsCtx: number) => ({
  new_task: { type: "noul" as const, noul: newTask },
  needs_context: { type: "noul" as const, noul: needsCtx },
});

test("no session -> nothing to reset", () => {
  assert.deepEqual(idleDecision(false, 0, 1000), { fresh: false, reason: "no-session" });
});

test("idle past the window resets without asking jev", () => {
  const now = 10_000_000;
  assert.deepEqual(idleDecision(true, now - DEFAULT_POLICY.idleMs - 1, now), { fresh: true, reason: "idle" });
  assert.equal(idleDecision(true, now - 1000, now), null);
});

test("topic change requires high new_task AND low needs_context", () => {
  assert.equal(topicDecision(answers(0.95, 0.05)).fresh, true);
  assert.equal(topicDecision(answers(0.95, 0.6)).fresh, false); // refers back -> keep
  assert.equal(topicDecision(answers(0.5, 0.05)).fresh, false); // not clearly new -> keep
  assert.equal(topicDecision(answers(0.8, 0.2)).fresh, true); // exactly at thresholds
});

test("pushTurn truncates and caps the window", () => {
  let r = pushTurn([], { role: "user", text: "x".repeat(1000) });
  assert.equal(r[0]!.text.length, 401);
  for (let i = 0; i < 10; i++) r = pushTurn(r, { role: "assistant", text: `t${i}` });
  assert.equal(r.length, 6);
  assert.equal(r[5]!.text, "t9");
});
