package upstream

import (
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
)

func measuresLiveHeap(s corpus.Script) bool {
	return s.Path == "runtime_test.go" && s.Test == "TestGC15281"
}

// The source checks the live allocation is at least 9 MiB and the
// post-clear delta at most 1 MiB. A bug prints a diagnostic, not a panic.
func TestChannelAllocationLifetime(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if !measuresLiveHeap(s) {
			continue
		}
		r := replay(s, report)
		if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Reference.Print != "" || r.Calls[0].Fast.Print != "" || r.Calls[0].Step.Print != "" {
			t.Fatalf("unexpected memory diagnostics: %+v", r)
		}
		return
	}
	t.Fatal("missing TestGC15281")
}
