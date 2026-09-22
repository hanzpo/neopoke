// Decides when a room should silently start a fresh pi session, so the user
// never has to type /new. Pure logic here; the daemon supplies Jev answers.
import type { BooleanQuestion, Answers } from "../../../../packages/jev/src/index.ts";

export interface Turn {
  role: "user" | "assistant";
  text: string;
}

export interface SessionPolicy {
  /** Start fresh after this much silence, regardless of content. */
  idleMs: number;
  /** Jev P(new task) must be at least this ... */
  newTaskMin: number;
  /** ... and P(needs prior context) at most this, to reset on topic change. */
  needsContextMax: number;
}

export const DEFAULT_POLICY: SessionPolicy = {
  idleMs: 60 * 60 * 1000,
  newTaskMin: 0.8,
  needsContextMax: 0.2,
};

export const SESSION_QUESTIONS = {
  new_task: {
    type: "noul",
    instructions:
      "Does `prompt` begin a new topic or task, unrelated to both `recent_turns` and `recent_notices`? " +
      "`recent_notices` are messages neo posted into the chat by itself (reminders, deadline changes, urgent mail).",
    criteria: {
      true: "`prompt` changes subject or goal; it is not a follow-up, correction, or continuation of anything in `recent_turns` or a reply to anything in `recent_notices`.",
      false: "`prompt` continues, refines, answers, or refers back to something in `recent_turns`, or responds to one of `recent_notices`.",
    },
  } satisfies BooleanQuestion,
  needs_context: {
    type: "noul",
    instructions: "Would a good answer to `prompt` require the content of `recent_turns` or `recent_notices`?",
    criteria: {
      true: "`prompt` uses pronouns, 'that', 'it', 'the same', disputes or corrects something already said, or otherwise depends on what was just discussed or posted.",
      false: "`prompt` is self-contained and could be answered well by someone who saw neither.",
    },
  } satisfies BooleanQuestion,
};

export type SessionAnswers = Answers<typeof SESSION_QUESTIONS>;

export interface FreshDecision {
  fresh: boolean;
  reason: "no-session" | "idle" | "topic-change" | "continue" | "jev-unavailable";
}

/** Idle check needs no model call.
 *
 *  `lastNoticeMs` is when neo last posted into the room by itself (a reminder, a deadline
 *  change). That counts as activity: if neo spoke five minutes ago, Hanz's next message is
 *  probably a reply to it, and starting a fresh thread there loses exactly the context he
 *  is talking about. */
export function idleDecision(
  hasSession: boolean,
  lastActivityMs: number,
  nowMs: number,
  policy: SessionPolicy = DEFAULT_POLICY,
  lastNoticeMs = 0,
): FreshDecision | null {
  if (!hasSession) return { fresh: false, reason: "no-session" };
  if (nowMs - Math.max(lastActivityMs, lastNoticeMs) > policy.idleMs) return { fresh: true, reason: "idle" };
  return null; // undecided; ask Jev
}

/** Topic-change check from Jev answers. Conservative: both conditions must hold. */
export function topicDecision(answers: SessionAnswers, policy: SessionPolicy = DEFAULT_POLICY): FreshDecision {
  const newTask = answers.new_task.noul;
  const needsCtx = answers.needs_context.noul;
  if (newTask >= policy.newTaskMin && needsCtx <= policy.needsContextMax) return { fresh: true, reason: "topic-change" };
  return { fresh: false, reason: "continue" };
}

/** Keep a compact rolling transcript for Jev state. */
export function pushTurn(recent: Turn[], turn: Turn, max = 6, maxChars = 400): Turn[] {
  const text = turn.text.length > maxChars ? turn.text.slice(0, maxChars) + "…" : turn.text;
  return [...recent, { role: turn.role, text }].slice(-max);
}
