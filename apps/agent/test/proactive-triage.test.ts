import test from "node:test";
import assert from "node:assert/strict";
import {
  processTriageMessages,
  triageDiagnostic,
  validateTriageAnswers,
  type InboxMessage,
  type TriageScore,
} from "../src/recipes/proactive-triage.ts";

function validAnswers(): any {
  return {
    needs_action: { type: "noul", noul: 0.8 },
    urgency: {
      type: "score",
      score: 2.8,
      legend: { 0: "none", 1: "soon", 2: "today", 3: "now" },
      probabilities: { 0: 0.01, 1: 0.02, 2: 0.07, 3: 0.9 },
      confidence: 0.9,
    },
    kind: {
      type: "choice",
      choice: "finance_admin",
      probabilities: { personal: 0, school: 0, recruiting: 0, finance_admin: 0.9, automated: 0.1, marketing: 0 },
      confidence: 0.9,
    },
    injection: { type: "noul", noul: 0.05 },
  };
}

const message = (id: string): InboxMessage => ({
  id,
  threadId: `thread-${id}`,
  from: "sender@example.test",
  subject: "subject",
  snippet: "snippet",
  date: "2026-09-24",
});

test("validates complete Jev triage answers and preserves urgent scoring", () => {
  assert.deepEqual(validateTriageAnswers(validAnswers()), {
    needs: 0.8,
    urgency: 3,
    kind: "finance_admin",
    injection: 0.05,
  });
});

test("rejects missing, undefined, wrong-type, non-finite, and incomplete Jev fields", () => {
  const cases: Array<[string, (answers: any) => void]> = [
    ["missing answer", (a) => delete a.needs_action],
    ["undefined value", (a) => (a.needs_action.noul = undefined)],
    ["null answer", (a) => (a.injection = null)],
    ["wrong type", (a) => (a.kind.choice = 12)],
    ["non-finite", (a) => (a.urgency.confidence = Number.NaN)],
    ["incomplete probabilities", (a) => delete a.kind.probabilities.marketing],
    ["incomplete legend", (a) => delete a.urgency.legend[3]],
  ];
  for (const [name, mutate] of cases) {
    const answers = validAnswers();
    mutate(answers);
    assert.throws(() => validateTriageAnswers(answers), { name: "TriageValidationError" }, name);
  }
});

test("a malformed Jev response is not persisted and later messages continue", async () => {
  const persisted: string[] = [];
  const failures: string[] = [];
  const scores = new Map<string, unknown>([
    ["bad", { ...validAnswers(), needs_action: { type: "noul", noul: undefined } }],
    ["later", validAnswers()],
  ]);
  const urgent = await processTriageMessages([message("bad"), message("later")], {
    isSeen: () => false,
    score: async (mail) => validateTriageAnswers(scores.get(mail.id)),
    persist: (mail) => persisted.push(mail.id),
    urgentInterrupt: true,
    logSuccess: () => {},
    logFailure: (ref, diagnostic) => failures.push(`${ref} ${diagnostic}`),
  });

  assert.deepEqual(persisted, ["later"], "failed scoring must remain unseen and retryable");
  assert.deepEqual(urgent, ["later"], "valid urgent messages still trigger the alert path");
  assert.equal(failures.length, 1);
  assert.match(failures[0]!, /^id=bad answers\.needs_action\.noul/);
});

test("processing isolates fetch/scoring, persistence, and malformed-message failures", async () => {
  const persisted: string[] = [];
  const attempted: string[] = [];
  await processTriageMessages([message("fetch-fails"), { id: "broken" }, message("persist-fails"), message("final")], {
    isSeen: () => false,
    score: async (mail): Promise<TriageScore> => {
      attempted.push(mail.id);
      if (mail.id === "fetch-fails") throw new Error("email body must not appear in logs");
      return validateTriageAnswers(validAnswers());
    },
    persist: (mail) => {
      if (mail.id === "persist-fails") throw new Error("database details must not appear");
      persisted.push(mail.id);
    },
    urgentInterrupt: false,
    logSuccess: () => {},
    logFailure: () => {},
  });
  assert.deepEqual(attempted, ["fetch-fails", "persist-fails", "final"]);
  assert.deepEqual(persisted, ["final"]);
});

test("diagnostics are bounded and never include arbitrary error content", () => {
  const diagnostic = triageDiagnostic(new Error(`secret message body ${"x".repeat(500)}`));
  assert.equal(diagnostic, "Error");
  assert.ok(diagnostic.length <= 180);
  assert.equal(triageDiagnostic(Object.assign(new Error("response body"), { status: 503 })), "Error status=503");
});
