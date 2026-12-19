package upstream

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
)

// Check the publicly observable behavior of both declarations from the
// SCCP test, independently of either compiler's internal representation.
func TestReplayMethodAndClosure(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if !methodAndClosure(s) {
			continue
		}
		checkResults(t, replay(s, report), map[string][]string{
			"T.Double": {"p.T:80"},
			"closure":  {"int:1", "int:1", "int:1", "int:1"},
		})
		return
	}
	t.Fatal("missing", sccpTest)
}

func methodAndClosure(s corpus.Script) bool {
	return s.Path == "transform/sccp/sccp_test.go" && s.Test == sccpTest && s.Package == "p"
}

func TestReplayReturnedFunction(t *testing.T) {
	const src = `package p
func Make(n int) func() int {
 if n == 0 { return nil }
 return func() int { n++; return n }
}`
	r := replay(corpus.Script{Source: src, Package: "p"}, &corpus.Report{})
	checkResults(t, r, map[string][]string{"Make": {"<nil>:<nil>", "int:2", "int:6", "int:3"}})
	if got := entries(src + "\nfunc Run() int {return Make(1)()}"); len(got) != 1 || got[0].name != "Run" {
		t.Fatalf("changed direct entries: %v", got)
	}
}

func checkResults(t *testing.T, r row, want map[string][]string) {
	t.Helper()
	if r.Status != "match" || len(r.Calls) != len(want) {
		t.Fatalf("%+v", r)
	}
	for _, c := range r.Calls {
		values, ok := want[c.Name]
		if !ok || !slices.Equal(c.Reference.Values, values) {
			t.Fatalf("%+v, want %v", c, values)
		}
		delete(want, c.Name)
	}
}
