package daemon

import (
	"slices"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

func TestSettingsKnowEveryAgent(t *testing.T) {
	spec, _ := settings.Lookup("durable.agent")
	if !slices.Equal(spec.OneOf, tasks.AgentIDs()) || spec.Default != tasks.DefaultAgent {
		t.Fatal(spec.OneOf, tasks.AgentIDs())
	}
	for _, id := range tasks.AgentIDs() {
		if _, ok := settings.Lookup("durable.model." + id); !ok {
			t.Fatal("no model setting for", id)
		}
	}
}
