//go:build instruction

package upstream

import (
	"os"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Every successful compilation must survive export, load and replay.
func TestReplayLoadedCorpus(t *testing.T) {
	var batch replayBatch
	out := batch.collect(t, func(p *x.Program, opt compiler.Options, bindings x.Bindings) (*x.Program, error) {
		wire, err := x.MarshalBytecode(p)
		if err != nil {
			t.Errorf("could not export bytecode: %v", err)
			return nil, err
		}
		q, err := opt.LoadBytecode(wire, bindings)
		clear(wire)
		if err != nil {
			t.Errorf("could not load exported bytecode: %v", err)
			return nil, err
		}
		batch.Images++
		return q, nil
	})
	if out == nil {
		return
	}
	writeReport(t, os.Getenv("IXGO_LOADED_REPORT"), out)
	t.Logf("loaded %d programs, scripts %v, calls %v", batch.Images, out.Counts, out.Probes)
	out.checkCoverage(t)
	if out.Counts["match"] < 690 || out.Counts["reference_error"] != 0 {
		t.Errorf("loaded replay coverage: %v", out.Counts)
	}
	if path := os.Getenv("IXGO_REPORT"); path != "" {
		checkLoadedReport(t, path, out)
	}
}

func checkLoadedReport(t *testing.T, path string, loaded *summary) {
	t.Helper()
	var source summary
	readReport(t, path, &source)
	if len(source.Rows) != len(loaded.Rows) {
		t.Fatal("source and bytecode corpora differ")
	}
	for j, got := range loaded.Rows {
		want := source.Rows[j]
		if got.ID != want.ID {
			t.Fatalf("source %s, loaded %s", want.ID, got.ID)
		}
		if got.Status != want.Status || !reflect.DeepEqual(got.Calls, want.Calls) {
			t.Errorf("%s: source %s %v, loaded %s %v", got.ID, want.Status, want.Calls, got.Status, got.Calls)
		}
	}
}
