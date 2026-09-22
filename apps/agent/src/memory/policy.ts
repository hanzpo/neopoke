// Pure decision logic for memory. Jev decides; code applies thresholds.
// Questions follow docs.typesafe.ai: full judgment in instructions, state
// referenced by backtick path, literal criteria, speculative fan-out.
import type { BooleanQuestion, ChoiceQuestion, ScoreQuestion, Answers } from "../../../../packages/jev/src/index.ts";
import type { Fact, FactKind } from "./store.ts";

export interface Turn {
  role: "user" | "assistant";
  text: string;
}

// ---- write gate: does this message contain something worth remembering? ----

export const GATE_QUESTIONS = {
  has_fact: {
    type: "noul",
    instructions:
      "Does `prompt` tell us something about Hanz that will still be true weeks from now: a preference, a fact about his life, family, work, tools, or setup, a goal, or a decision? Any message where he asks to remember something counts as true.",
    criteria: {
      true: "`prompt` states a lasting preference, a personal fact (including about family or friends), a tool or setup he uses, a goal, or a decision; or he says 'remember', 'note that', or 'for future reference'.",
      false:
        "`prompt` is only a question, a request for work, a reaction, small talk, or a state that lasts hours or days like being tired, busy, or hungry.",
    },
  } satisfies BooleanQuestion,
  kind: {
    type: "choice",
    instructions: "If `prompt` contains something to remember, what kind is it? Pick `none` when nothing durable is stated.",
    criteria: {
      preference: "How Hanz likes things done, his tastes, his style rules.",
      fact: "A stable fact about his life, work, tools, people, accounts, or setup.",
      goal: "Something he is trying to achieve or a plan he has committed to.",
      ephemeral: "True only for days or weeks: travel this week, a deadline this month, a current mood.",
      none: "Nothing durable is stated.",
    },
  } satisfies ChoiceQuestion,
};
export type GateAnswers = Answers<typeof GATE_QUESTIONS>;

export interface GateDecision {
  extract: boolean;
  kind: FactKind | "none";
  p: number;
}

const REMEMBER_RE = /\b(remember|note that|for future reference|don't forget|keep in mind)\b/i;

/** Deterministic part: an explicit ask to remember never goes through the model. */
export function explicitRemember(prompt: string): boolean {
  return REMEMBER_RE.test(prompt);
}

/**
 * Extraction is cheap and reversible, so the bar is moderate: P(has_fact) >= 0.5,
 * or a confident non-none kind with P(has_fact) >= 0.35 (the two questions are
 * independent signals; agreement from either side is enough).
 */
export function gateDecision(a: GateAnswers, minP = 0.5): GateDecision {
  const kind = a.kind.choice as FactKind | "none";
  const p = a.has_fact.noul;
  const extract = kind !== "none" && (p >= minP || (p >= 0.35 && a.kind.confidence >= 0.8));
  return { extract, kind, p };
}

// ---- supersede: does a new fact restate or update an existing one? ----

export function supersedeQuestion(candidates: Fact[]): ChoiceQuestion {
  const criteria: Record<string, string | null> = {
    none: "`new_fact` is about something different from every existing fact listed in `existing`.",
  };
  for (const c of candidates) criteria[`f${c.id}`] = `\`new_fact\` restates, refines, or updates existing fact #${c.id}: "${c.text}"`;
  return {
    type: "choice",
    instructions:
      "Which fact in `existing` does `new_fact` restate or update, so that the old one should be replaced by the new one? Choose `none` if `new_fact` is genuinely new information.",
    criteria,
  };
}

export function supersedeDecision(answer: Answers<{ s: ChoiceQuestion }>["s"], minConf = 0.6): number | null {
  if (answer.choice === "none" || answer.confidence < minConf) return null;
  const m = /^f(\d+)$/.exec(answer.choice);
  return m ? Number(m[1]) : null;
}

// ---- recall: which stored facts matter for this prompt? ----

const REL_LEVELS = [
  "not relevant to `prompt`",
  "loosely related; might inform tone or assumptions",
  "directly useful for answering `prompt` well",
];

export function relevanceQuestions(candidates: Fact[]): Record<string, ScoreQuestion> {
  const qs: Record<string, ScoreQuestion> = {};
  for (const c of candidates) {
    qs[`r${c.id}`] = {
      type: "score",
      instructions: `How relevant is stored fact #${c.id} ("${c.text}") to answering \`prompt\` in the context of \`recent_turns\`?`,
      criteria: REL_LEVELS,
    };
  }
  return qs;
}

export interface RecallPick {
  fact: Fact;
  score: number;
}

/** Keep facts whose most probable level is at least "loosely related", best first, capped. */
export function recallDecision(
  candidates: Fact[],
  answers: Record<string, { score: number; probabilities?: Record<string, number> }>,
  max = 5,
  minLevel = 1,
): RecallPick[] {
  const picks: RecallPick[] = [];
  for (const c of candidates) {
    const a = answers[`r${c.id}`];
    if (!a) continue;
    const level = argmax(a.probabilities, a.score);
    if (level >= minLevel) picks.push({ fact: c, score: a.score });
  }
  return picks.sort((x, y) => y.score - x.score).slice(0, max);
}

function argmax(probs: Record<string, number> | undefined, fallback: number): number {
  let best = -1;
  let bestP = -1;
  for (const [k, p] of Object.entries(probs ?? {})) {
    const i = Number(k);
    if (Number.isInteger(i) && p > bestP) {
      bestP = p;
      best = i;
    }
  }
  return best >= 0 ? best : Math.round(fallback);
}

/** Render recalled facts for the manager's prompt. */
export function renderMemoryBlock(picks: RecallPick[]): string {
  if (picks.length === 0) return "";
  return [
    "[memory] Things you know about Hanz from earlier conversations:",
    ...picks.map((p) => `- (#${p.fact.id}) ${p.fact.text}`),
    "[/memory]",
  ].join("\n");
}
