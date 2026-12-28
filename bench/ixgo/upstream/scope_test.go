package upstream

import (
	"os"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
)

// The pinned ixgo release predates TestScopedExit. Both replays require
// the same unique input when running against the local suite.
func scopedExitFixture(t *testing.T) (*corpus.Report, corpus.Script) {
	t.Helper()
	report := scanCorpus(t)
	const path, name = "scoped_exit_test.go", "TestScopedExit"
	sources := scriptsFor(report, path, name, "main")
	if len(sources) == 0 && os.Getenv("IXGO_SUITE") != "local" {
		t.Skip("scoped exit fixture unavailable")
	}
	if len(sources) != 1 {
		t.Fatal("scoped exit fixtures", len(sources))
	}
	return report, mainScript(t, report, path, name)
}

// Exercise the real scope implementation in testdata. In particular, its
// deferred recovery must not absorb a panic unrelated to its own exit.
func TestReplayScopedExit(t *testing.T) {
	report, s := scopedExitFixture(t)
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
}
