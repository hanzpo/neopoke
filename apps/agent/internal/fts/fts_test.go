package fts

import "testing"

func TestQuery(t *testing.T) {
	if got := Query("what did we say about litestream last week", 12); got != `"litestream"` {
		t.Fatal(got)
	}
	if got := Query("the and for", 12); got != "" {
		t.Fatal(got)
	}
	if got := Query("Postgres postgres 'node.js' C++ ...", 12); got != `"postgres" OR "node.js" OR "c++"` {
		t.Fatal(got)
	}
}
