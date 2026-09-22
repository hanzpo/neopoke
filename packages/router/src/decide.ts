import type { ChoiceQuestion, BooleanQuestion, ScoreQuestion, Answers } from "@neopoke/jev";
import type { Complexity, ProviderEntry, ThinkingLevel } from "./registry.ts";

export interface RouteQuestions {
  route: ChoiceQuestion;
  new_task: BooleanQuestion;
  background: BooleanQuestion;
  complexity: ScoreQuestion;
  [k: string]: ChoiceQuestion | BooleanQuestion | ScoreQuestion;
}

export interface TranscriptTurn {
  role: "user" | "assistant" | "tool";
  text: string;
}

export interface RouteState {
  current_provider: string | null;
  recent_turns: TranscriptTurn[];
  prompt: string;
}

const COMPLEXITY_LEVELS: Complexity[] = ["trivial", "moderate", "hard"];

/**
 * Questions follow docs.typesafe.ai guidance: the full judgment lives in
 * `instructions` (ids are not sent to the model), state fields are referenced
 * by backtick path, boundaries are stated literally, and every question the
 * code might need is asked in the same call (speculative fan-out).
 */
export function buildQuestions(providers: ProviderEntry[], current: string | null): RouteQuestions {
  const criteria: Record<string, unknown> = {};
  for (const p of providers) {
    const base = typeof p.criteria === "string" ? { what: p.criteria } : { ...p.criteria };
    if (p.id === current)
      (base as any).note = "This handled the previous turn. Prefer it for follow-ups unless another option is clearly better for `prompt`.";
    criteria[p.id] = base;
  }
  return {
    route: {
      type: "choice",
      instructions:
        "Which handler should answer `prompt`? Use `recent_turns` only to understand what `prompt` refers to. " +
        "Judge by the kind of work `prompt` requires (conversation, careful reasoning, or editing files in a repository), not by its topic.",
      criteria: criteria as Record<string, string | null>,
    },
    new_task: {
      type: "noul",
      instructions: "Does `prompt` begin a new task that does not depend on `recent_turns`?",
      criteria: {
        true: "`prompt` changes subject or goal, and could be answered well with no memory of `recent_turns`.",
        false: "`prompt` continues, refines, or refers back to something in `recent_turns`.",
      },
    },
    background: {
      type: "noul",
      instructions:
        "Would completing `prompt` require many tool calls or more than about a minute of work, so it should run in the background and report back?",
      criteria: {
        true: "Implementing a feature, editing several files, running and fixing tests, researching across many sources, or any job described as long.",
        false: "One reply, or at most two or three quick tool calls, finishes it.",
      },
    },
    complexity: {
      type: "score",
      instructions: "How much careful reasoning does answering `prompt` require?",
      criteria: [
        "trivial: a lookup, a one-line edit, or a direct question with a well-known answer",
        "moderate: needs a few steps of thought or reading some code before answering",
        "hard: subtle, several interacting constraints, easy to get wrong, expensive if wrong",
      ],
    },
  };
}

export interface Decision {
  provider: string;
  switched: boolean;
  reason: string;
  newTask: boolean;
  background: boolean;
  complexity: Complexity;
  thinking?: ThinkingLevel;
  probabilities: Record<string, number>;
  confidence: number;
}

export interface DecideOptions {
  /** minimum probability margin over the current provider to switch */
  switchMargin?: number;
  /** below this route confidence, stay put */
  minConfidence?: number;
}

/** Pure: turns Jev answers into a routing decision with hysteresis. */
export function decide(
  answers: Answers<RouteQuestions>,
  current: string | null,
  providers: ProviderEntry[],
  opts: DecideOptions = {},
): Decision {
  const margin = opts.switchMargin ?? 0.3;
  const minConf = opts.minConfidence ?? 0.5;
  const ids = new Set(providers.map((p) => p.id));
  const route = answers.route;
  const probs = route.probabilities as Record<string, number>;

  // Score: use the most probable level, not the interpolated value (docs: scores are for thresholds, not magnitudes).
  const complexity = argmaxLevel(answers.complexity.probabilities, answers.complexity.score);
  const newTask = answers.new_task.noul >= 0.5;
  const background = answers.background.noul >= 0.5;

  const currentOk = current !== null && ids.has(current);
  let provider: string;
  let reason: string;

  if (!ids.has(route.choice)) {
    provider = currentOk ? current! : providers[0]!.id;
    reason = `jev chose unknown "${route.choice}"; kept ${provider}`;
  } else if (!currentOk) {
    provider = route.choice;
    reason = `no current provider; jev chose ${provider}`;
  } else if (route.choice === current) {
    provider = current!;
    reason = `jev agrees with current (${(probs[current!] ?? 0).toFixed(2)})`;
  } else if (route.confidence < minConf) {
    provider = current!;
    reason = `low confidence ${route.confidence.toFixed(2)} < ${minConf}; stayed`;
  } else if ((probs[route.choice] ?? 0) - (probs[current!] ?? 0) < margin) {
    provider = current!;
    reason = `margin ${((probs[route.choice] ?? 0) - (probs[current!] ?? 0)).toFixed(2)} < ${margin}; stayed`;
  } else {
    provider = route.choice;
    reason = `switched: ${provider} ${(probs[provider] ?? 0).toFixed(2)} vs ${current} ${(probs[current!] ?? 0).toFixed(2)}`;
  }

  const entry = providers.find((p) => p.id === provider);
  const thinking = entry?.thinking?.[complexity] ?? defaultThinking(complexity);

  return {
    provider,
    switched: provider !== current,
    reason,
    newTask,
    background,
    complexity,
    thinking,
    probabilities: probs,
    confidence: route.confidence,
  };
}

function argmaxLevel(probs: Record<string, number> | undefined, fallbackScore: number): Complexity {
  let best = -1;
  let bestP = -1;
  for (const [k, p] of Object.entries(probs ?? {})) {
    const i = Number(k);
    if (Number.isInteger(i) && p > bestP) {
      bestP = p;
      best = i;
    }
  }
  if (best < 0) best = Math.round(fallbackScore);
  return COMPLEXITY_LEVELS[Math.max(0, Math.min(COMPLEXITY_LEVELS.length - 1, best))]!;
}

function defaultThinking(c: Complexity): ThinkingLevel {
  return c === "hard" ? "high" : c === "moderate" ? "medium" : "low";
}
