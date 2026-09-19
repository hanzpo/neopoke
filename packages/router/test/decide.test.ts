import { test } from "node:test";
import assert from "node:assert/strict";
import { buildQuestions, decide } from "../src/decide.ts";
import type { ProviderEntry } from "../src/registry.ts";

const providers: ProviderEntry[] = [
  { id: "codex", kind: "pi", model: "openai-codex/gpt", criteria: "default" },
  { id: "opus", kind: "pi", model: "anthropic/opus", criteria: "hard", thinking: { hard: "xhigh" } },
  { id: "cc", kind: "subprocess", command: ["claude", "-p"], criteria: "coding" },
];

const answers = (choice: string, probs: Record<string, number>, conf = 0.9, complexity = 1, newTask = 0.1, background = 0.1) => ({
  route: { type: "choice" as const, choice, probabilities: probs, confidence: conf },
  new_task: { type: "noul" as const, noul: newTask },
  background: { type: "noul" as const, noul: background },
  complexity: { type: "score" as const, score: complexity, legend: {}, probabilities: {}, confidence: 0.8 },
});

test("questions include every provider and mark the current one", () => {
  const q = buildQuestions(providers, "codex");
  assert.deepEqual(Object.keys(q.route.criteria), ["codex", "opus", "cc"]);
  assert.match((q.route.criteria.codex as any).note, /previous turn/);
  assert.equal((q.route.criteria.opus as any).note, undefined);
  assert.equal((q.route.criteria.opus as any).what, "hard");
});

test("stays on current when jev agrees", () => {
  const d = decide(answers("codex", { codex: 0.8, opus: 0.1, cc: 0.1 }), "codex", providers);
  assert.equal(d.provider, "codex");
  assert.equal(d.switched, false);
});

test("switches only past the margin", () => {
  const small = decide(answers("opus", { codex: 0.4, opus: 0.55, cc: 0.05 }), "codex", providers);
  assert.equal(small.provider, "codex");
  const big = decide(answers("opus", { codex: 0.1, opus: 0.85, cc: 0.05 }), "codex", providers);
  assert.equal(big.provider, "opus");
  assert.equal(big.switched, true);
});

test("low confidence stays put", () => {
  const d = decide(answers("opus", { codex: 0.1, opus: 0.9, cc: 0 }, 0.3), "codex", providers);
  assert.equal(d.provider, "codex");
});

test("no current provider takes jev's pick", () => {
  const d = decide(answers("cc", { codex: 0.2, opus: 0.1, cc: 0.7 }), null, providers);
  assert.equal(d.provider, "cc");
});

test("unknown choice falls back", () => {
  const d = decide(answers("ghost", { ghost: 1 }), "codex", providers);
  assert.equal(d.provider, "codex");
  assert.match(d.reason, /unknown/);
});

test("complexity maps to thinking with per-provider override", () => {
  const hard = decide(answers("opus", { codex: 0, opus: 1, cc: 0 }, 0.95, 2), "codex", providers);
  assert.equal(hard.complexity, "hard");
  assert.equal(hard.thinking, "xhigh");
  const easy = decide(answers("codex", { codex: 1, opus: 0, cc: 0 }, 0.95, 0), "codex", providers);
  assert.equal(easy.thinking, "low");
});

test("flags new task and background", () => {
  const d = decide(answers("codex", { codex: 1, opus: 0, cc: 0 }, 0.9, 1, 0.8, 0.7), "codex", providers);
  assert.equal(d.newTask, true);
  assert.equal(d.background, true);
});
