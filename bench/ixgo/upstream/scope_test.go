package upstream

import (
	"os"
	"slices"
	"testing"
)

// Exercise the real scope implementation in testdata. In particular, its
// deferred recovery must not absorb a panic unrelated to its own exit.
func TestReplayScopedExit(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Test != "TestScopedExit" || s.Package != "main" {
			continue
		}
		r := replay(s, report)
		if r.Status != "panic_match" || len(r.Calls) != 3 {
			t.Fatalf("%+v", r)
		}
		run, bad := r.Calls[1], r.Calls[2]
		if run.Name != "Run" || run.Status != "match" || !slices.Equal(run.Fast.Values, []string{"int:2", "int:4", "int:6", "int:8"}) {
			t.Fatalf("scope effects: %+v", run)
		}
		if bad.Name != "Nil" || bad.Status != "panic_match" || bad.Fast.Failure != "error: runtime error: invalid memory address or nil pointer dereference" {
			t.Fatalf("wrong recovery: %+v", bad)
		}
		return
	}
	if os.Getenv("IXGO_SUITE") == "local" {
		t.Fatal("missing scoped exit script")
	}
}
