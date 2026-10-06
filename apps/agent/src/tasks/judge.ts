// The Jev questions behind tasks: which kind a new task is, and what a durable
// session's state is when Claude stops or goes quiet. Hooks say when something
// happened; these say what it means. Pure question definitions + decision logic.
import type { Answers, BooleanQuestion, ChoiceQuestion } from "../../../../packages/jev/src/index.ts";
import type { TaskKind } from "./store.ts";

export const KIND_QUESTIONS = {
  kind: {
    type: "choice",
    instructions:
      "`goal` is a job the assistant is about to hand to a background agent. Which kind of agent should run it? " +
      "`message` is what Hanz said that led to it; if he names the kind (durable, long, Claude, or quick, small), that decides it.",
    criteria: {
      ephemeral:
        "Short and simple: look something up, find a due date, read a page or an email, summarise, run a few commands. A cheap model finishes it in minutes.",
      durable:
        "Hard or long: write or change code in a repository, debug something subtle, a multi-step project, careful reasoning, anything Hanz may want to watch or take over.",
    },
  } satisfies ChoiceQuestion<TaskKind>,
};

export const STOP_QUESTIONS = {
  state: {
    type: "choice",
    instructions: "Claude Code was given `goal` and has just stopped. `last_message` is what it said last. What does Claude's stop mean?",
    criteria: {
      finished: "It reports the goal done (or done as far as it can go) and is not waiting on anything from Hanz.",
      needs_hanz:
        "It asks Hanz a question, needs a decision, a credential, access or something only he can do, or says it is stuck and cannot continue alone.",
    },
  } satisfies ChoiceQuestion<"finished" | "needs_hanz">,
};

export const STUCK_QUESTIONS = {
  waiting: {
    type: "noul",
    instructions:
      "`screen` is the current terminal screen of a Claude Code session that has been silent for a while. Is it waiting for a person to answer something?",
    criteria: {
      true: "It shows a question, a menu, a confirmation dialog, a login prompt, or an error asking what to do.",
      false: "It is working (a spinner, tool output, a running command) or sitting at its normal empty prompt.",
    },
  } satisfies BooleanQuestion,
};

export type KindAnswers = Answers<typeof KIND_QUESTIONS>;
export type StopAnswers = Answers<typeof STOP_QUESTIONS>;

/** Only call a stop "finished" when Jev is confident; when in doubt, ask Hanz. */
export function stopDecision(a: StopAnswers, minConfidence = 0.6): "finished" | "needs_hanz" {
  return a.state.choice === "finished" && a.state.probabilities.finished >= minConfidence ? "finished" : "needs_hanz";
}

/** Durable only when Jev leans that way clearly; otherwise the cheap path. */
export function kindDecision(a: KindAnswers, minDurable = 0.55): TaskKind {
  return a.kind.probabilities.durable >= minDurable ? "durable" : "ephemeral";
}
