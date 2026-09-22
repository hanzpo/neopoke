import { test } from "node:test";
import assert from "node:assert/strict";
import { MemoryStore } from "../src/memory/store.ts";
import { toFtsQuery } from "../src/lib/fts.ts";
import {
  gateDecision,
  explicitRemember,
  supersedeDecision,
  supersedeQuestion,
  recallDecision,
  relevanceQuestions,
  renderMemoryBlock,
} from "../src/memory/policy.ts";
import { parseFacts } from "../src/memory/extract.ts";

test("store: insert, fts search, supersede, forget, expiry", () => {
  const s = new MemoryStore(":memory:");
  const a = s.insert("Hanz prefers spaces over tabs.", "preference");
  const b = s.insert("Hanz uses neovim as his editor.", "fact");
  const e = s.insert("Hanz is in Toronto this week.", "ephemeral", "auto", 7);
  assert.equal(s.count(), 3);
  assert.equal(s.search("what editor does hanz use")[0]!.id, b.id); // best bm25 match first; others are candidates for Jev
  const a2 = s.insert("Hanz prefers tabs now, not spaces.", "preference");
  s.supersede(a.id, a2.id);
  assert.ok(!s.live().some((f) => f.id === a.id));
  assert.ok(!s.search("spaces tabs").some((f) => f.id === a.id));
  assert.equal(s.forget(e.id), true);
  assert.equal(s.count(), 2);
  s.close();
});

test("toFtsQuery drops stopwords and quotes terms", () => {
  assert.equal(toFtsQuery("what editor does hanz use?"), '"editor" OR "hanz" OR "use"');
  assert.equal(toFtsQuery("the and for"), "");
});

test("explicit remember is deterministic", () => {
  assert.equal(explicitRemember("remember that my brother is Nathan"), true);
  assert.equal(explicitRemember("Note that I moved"), true);
  assert.equal(explicitRemember("what do you remember about me?"), true); // acceptable false positive: extraction is cheap
  assert.equal(explicitRemember("what's the capital of france"), false);
});

test("gate decision thresholds", () => {
  // confident kind rescues a middling has_fact
  assert.equal(
    gateDecision({
      has_fact: { type: "noul", noul: 0.4 },
      kind: { type: "choice", choice: "fact", probabilities: {} as any, confidence: 0.95 },
    }).extract,
    true,
  );
  assert.equal(
    gateDecision({
      has_fact: { type: "noul", noul: 0.4 },
      kind: { type: "choice", choice: "fact", probabilities: {} as any, confidence: 0.5 },
    }).extract,
    false,
  );
  assert.equal(
    gateDecision({
      has_fact: { type: "noul", noul: 0.9 },
      kind: { type: "choice", choice: "preference", probabilities: {} as any, confidence: 0.9 },
    }).extract,
    true,
  );
  assert.equal(
    gateDecision({
      has_fact: { type: "noul", noul: 0.2 },
      kind: { type: "choice", choice: "fact", probabilities: {} as any, confidence: 0.9 },
    }).extract,
    false,
  );
  assert.equal(
    gateDecision({
      has_fact: { type: "noul", noul: 0.95 },
      kind: { type: "choice", choice: "none", probabilities: {} as any, confidence: 0.9 },
    }).extract,
    false,
  );
});

test("supersede question lists candidates and decision parses ids", () => {
  const cands = [{ id: 7, text: "old", kind: "fact", source: "auto", created_at: "", superseded_by: null, expires_at: null } as any];
  const q = supersedeQuestion(cands);
  assert.deepEqual(Object.keys(q.criteria), ["none", "f7"]);
  assert.equal(supersedeDecision({ type: "choice", choice: "f7", probabilities: {}, confidence: 0.9 }), 7);
  assert.equal(supersedeDecision({ type: "choice", choice: "f7", probabilities: {}, confidence: 0.3 }), null);
  assert.equal(supersedeDecision({ type: "choice", choice: "none", probabilities: {}, confidence: 1 }), null);
});

test("recall keeps >= loosely related, best first, capped", () => {
  const f = (id: number) =>
    ({ id, text: `fact ${id}`, kind: "fact", source: "auto", created_at: "", superseded_by: null, expires_at: null }) as any;
  const cands = [f(1), f(2), f(3)];
  const qs = relevanceQuestions(cands);
  assert.deepEqual(Object.keys(qs), ["r1", "r2", "r3"]);
  const picks = recallDecision(cands, {
    r1: { score: 0.1, probabilities: { "0": 0.9, "1": 0.1, "2": 0 } },
    r2: { score: 1.9, probabilities: { "0": 0, "1": 0.1, "2": 0.9 } },
    r3: { score: 1.0, probabilities: { "0": 0.2, "1": 0.7, "2": 0.1 } },
  });
  assert.deepEqual(
    picks.map((p) => p.fact.id),
    [2, 3],
  );
  assert.match(renderMemoryBlock(picks), /\(#2\) fact 2/);
  assert.equal(renderMemoryBlock([]), "");
});

test("parseFacts tolerates prose around the array and bad kinds", () => {
  const out = parseFacts(
    'Sure! Here:\n[{"text":"Hanz likes ducks.","kind":"preference"},{"text":"x","kind":"fact"},{"text":"Hanz is at UW.","kind":"weird"}]\nthanks',
  );
  assert.deepEqual(out, [
    { text: "Hanz likes ducks.", kind: "preference" },
    { text: "Hanz is at UW.", kind: "fact" },
  ]);
  assert.deepEqual(parseFacts("nothing here"), []);
});
