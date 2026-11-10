package daemon

import (
	"fmt"
	"slices"

	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// offeredAgents are the coding agents new tasks may use, from durable.agents, limited to
// ones this build knows. Every agent stays registered, so older tasks keep working.
func offeredAgents(st *settings.Store) []string {
	var out []string
	if st != nil {
		for _, id := range st.Strings("durable.agents") {
			if tasks.AgentByID(id) != nil && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		out = []string{tasks.DefaultAgent}
	}
	return out
}

// defaultAgent is durable.agent when it's offered, else the first offered agent.
func defaultAgent(st *settings.Store) string {
	offered := offeredAgents(st)
	if st != nil {
		if id := st.String("durable.agent"); slices.Contains(offered, id) {
			return id
		}
	}
	return offered[0]
}

// checkOffered refuses an agent that's known but turned off.
func checkOffered(id string, offered []string) error {
	if err := tasks.CheckAgent(id); err != nil {
		return err
	}
	if id != "" && !slices.Contains(offered, id) {
		return fmt.Errorf("%s is turned off; turn it on under Agents offered in settings", tasks.AgentByID(id).Name())
	}
	return nil
}
