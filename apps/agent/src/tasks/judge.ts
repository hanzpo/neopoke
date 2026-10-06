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

export type StopVerdict = "finished" | "needs_hanz" | "continuing";

export const STOP_QUESTIONS = {
  state: {
    type: "choice",
    instructions:
      "Claude Code was given `goal` and has just ended a turn. `last_message` is what it said last. What does the end of this turn mean?",
    criteria: {
      finished:
        "It reports the goal done, or done as far as it can go, and nothing is still running. Offering optional extras ('want me to also...?', 'I can next...') still counts as finished.",
      needs_hanz:
        "It cannot go on without Hanz: it asks a question it needs answered, needs a decision, a credential or access, or says it is stuck.",
      continuing:
        "Work is still going on without Hanz: it is waiting for background agents, subagents, a build, tests or a long command, or says a result is still being produced, and it will carry on by itself.",
    },
  } satisfies ChoiceQuestion<StopVerdict>,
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

/** Still working wins when Jev leans that way (a false "continuing" only delays a ping; the
 *  watchdog catches a session that then goes quiet). "Finished" needs confidence; otherwise ask. */
export function stopDecision(a: StopAnswers, minFinished = 0.6, minContinuing = 0.5): StopVerdict {
  const p = a.state.probabilities;
  if ((p.continuing ?? 0) >= minContinuing) return "continuing";
  return a.state.choice === "finished" && p.finished >= minFinished ? "finished" : "needs_hanz";
}

/** Durable only when Jev leans that way clearly; otherwise the cheap path. */
export function kindDecision(a: KindAnswers, minDurable = 0.55): TaskKind {
  return a.kind.probabilities.durable >= minDurable ? "durable" : "ephemeral";
}
