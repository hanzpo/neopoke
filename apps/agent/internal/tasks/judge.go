// The Jev questions behind tasks: which kind a new task is, and what a durable
// session's state is when its agent stops or goes quiet. Hooks say when something
// happened; these say what it means. Pure question definitions + decision logic.

package tasks

import (
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
)

// KindQuestions asks which kind of agent should run a new task.
func KindQuestions() jev.Questions {
	return jev.Questions{
		"kind": jev.Choice(
			"`goal` is a job the assistant is about to hand to a background agent. Which kind should run it? "+
				"`message` is what "+owner.Name()+" said that led to it. Anything that reads or writes code is durable, however small or quick it sounds.",
			map[string]string{
				Ephemeral: "No code: search the web, read a page or an email, pull something from their calendar, make a calendar event, find a due date, summarise.",
				Durable:   "Touches code: read, review, audit, write, change, debug or run anything in a repository or project, however small.",
			},
		),
	}
}

// Stop verdicts.
const (
	VerdictFinished   = "finished"
	VerdictNeedsHanz  = "needs_hanz"
	VerdictContinuing = "continuing"
)

// StopQuestions asks what the end of an agent's turn means.
func StopQuestions() jev.Questions {
	return jev.Questions{
		"state": jev.Choice(
			"A coding agent was given `goal` and has just ended a turn. `last_message` is what it said last. What does the end of this turn mean?",
			map[string]string{
				VerdictFinished:   "It reports the goal done, or done as far as it can go, and nothing is still running. Offering optional extras ('want me to also...?', 'I can next...') still counts as finished.",
				VerdictNeedsHanz:  "It cannot go on without " + owner.Name() + ": it asks a question it needs answered, needs a decision, a credential or access, or says it is stuck.",
				VerdictContinuing: "Work is still going on without " + owner.Name() + ": it is waiting for background agents, subagents, a build, tests or a long command, or says a result is still being produced, and it will carry on by itself.",
			},
		),
	}
}

// StuckQuestions asks whether a silent session is waiting for a person.
var StuckQuestions = jev.Questions{
	"waiting": jev.Noul(
		"`screen` is the current terminal screen of a coding agent session that has been silent for a while. Is it waiting for a person to answer something?",
		"It shows a question, a menu, a confirmation dialog, a login prompt, or an error asking what to do.",
		"It is working (a spinner, tool output, a running command) or sitting at its normal empty prompt.",
	),
}

// StopDecision: still working wins when Jev leans that way (a false "continuing" only
// delays a ping; the watchdog catches a session that then goes quiet). "Finished"
// needs confidence; otherwise ask. Defaults: minFinished 0.6, minContinuing 0.5.
func StopDecision(a jev.Answers) string { return StopDecisionWith(a, 0.6, 0.5) }

// StopDecisionWith is StopDecision with explicit thresholds.
func StopDecisionWith(a jev.Answers, minFinished, minContinuing float64) string {
	s := a["state"]
	if s.Probabilities[VerdictContinuing] >= minContinuing {
		return VerdictContinuing
	}
	if s.Choice == VerdictFinished && s.Probabilities[VerdictFinished] >= minFinished {
		return VerdictFinished
	}
	return VerdictNeedsHanz
}

// KindDecision: durable only when Jev leans that way clearly (default 0.55); otherwise the cheap path.
func KindDecision(a jev.Answers) string { return KindDecisionWith(a, 0.55) }

// KindDecisionWith is KindDecision with an explicit threshold.
func KindDecisionWith(a jev.Answers, minDurable float64) string {
	if a["kind"].Probabilities[Durable] >= minDurable {
		return Durable
	}
	return Ephemeral
}
