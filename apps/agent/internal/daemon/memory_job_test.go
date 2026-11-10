package daemon

import (
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/scheduler"
)

func TestEnsureMemoryJobAddsTheNightlyTidyOnce(t *testing.T) {
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	st, _ := scheduler.NewStore(d)
	if err := ensureMemoryJob(st, ""); err != nil || len(st.List()) != 0 {
		t.Fatal("added without a room", err)
	}
	for range 2 {
		if err := ensureMemoryJob(st, "!room"); err != nil {
			t.Fatal(err)
		}
	}
	jobs := st.List()
	if len(jobs) != 1 {
		t.Fatal(len(jobs))
	}
	j := jobs[0]
	if j.Name != "memory-consolidate" || j.Expression != "0 4 * * *" || j.Timezone != "America/Toronto" || j.Kind != scheduler.Script || j.Payload != `{"path":"memory-consolidate"}` || j.TimeoutSeconds != 900 {
		t.Fatalf("%+v", j)
	}
}
