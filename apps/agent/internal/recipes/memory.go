package recipes

import "encoding/json"

// RunMemoryConsolidate is `memory-consolidate`: the daemon tidies neo's memory notes from the day's chat.
func RunMemoryConsolidate(args []string) error {
	env := DefaultEnv()
	env.loadEnv()
	return runMemoryConsolidate(env)
}

func runMemoryConsolidate(e *Env) error {
	out, err := e.daemonAPI("recipe:memory-consolidate", "POST", "/memory/consolidate", map[string]any{})
	if err != nil {
		return err
	}
	b, _ := json.Marshal(out)
	e.logf("%s", b)
	return nil
}
