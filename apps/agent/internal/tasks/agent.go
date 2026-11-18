package tasks

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/usage"
)

const (
	AgentClaude   = "claude"
	AgentCodex    = "codex"
	AgentOpenCode = "opencode"
)

const DefaultAgent = AgentClaude

type Launch struct {
	TaskID int64
	Base   string
	Token  string
	Repo   string
	Model  string
	// Session is the agent's own session to resume; "" starts a new one.
	Session string
}

type Agent interface {
	ID() string
	Name() string
	Command(l Launch) string
	Startup(screen string) (ready bool, keys []string)
	Interrupt() []string
	Hook(b HookBody) (HookBody, bool)
	Transcript(raw string) []TranscriptEntry
	Title(raw, path string, read ReadFile) string
	Limits(raw string) *usage.Limits
	LiveReply(screen string) string
}

var agents = map[string]Agent{}

func register(a Agent) { agents[a.ID()] = a }

func AgentByID(id string) Agent { return agents[id] }

func AgentIDs() []string {
	ids := make([]string, 0, len(agents))
	for id := range agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func AgentOf(t *Task) Agent {
	if a := agents[Str(t.Agent)]; a != nil {
		return a
	}
	return agents[DefaultAgent]
}

func AgentName(t *Task) string {
	if t.Kind != Durable {
		return ""
	}
	return AgentOf(t).Name()
}

func CheckAgent(id string) error {
	if id == "" || agents[id] != nil {
		return nil
	}
	return fmt.Errorf("unknown agent %q (one of %s)", id, strings.Join(AgentIDs(), ", "))
}

// No quotes inside: it has to fit in every agent's config on one shell line.
func hookCurl(l Launch) string {
	return fmt.Sprintf("curl -s -m 10 -o /dev/null -X POST -H content-type:application/json -H x-neopoke-hook:%s --data-binary @- %s", l.Token, l.hookURL())
}

func (l Launch) hookURL() string { return fmt.Sprintf("%s/durable/%d/hook", l.Base, l.TaskID) }
