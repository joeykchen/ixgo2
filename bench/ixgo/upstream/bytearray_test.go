package upstream

import (
	"runtime"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
)

// The corpus counts the raw literal separately. TestSliceToArrayPointer
// adjusts its expected runtime error for the Go version before calling RunFile.
func TestReplaySliceToArrayPointer(t *testing.T) {
	src := arrayMainSource(t, "TestSliceToArrayPointer")
	if strings.HasPrefix(runtime.Version(), "go1.2") {
		src = strings.ReplaceAll(src, "to pointer to array", "to array or pointer to array")
	}
	if _, err := ixgo.RunFile("main.go", src, nil, 0); err != nil {
		t.Fatal(err)
	}
	runArrayMain(t, src)
}

// The upstream test runs with GC enabled while named results are live
// across both an explicit panic and a nil dereference.
func TestReplayGCRecoveredNamedResults(t *testing.T) {
	src := arrayMainSource(t, "TestGCRecoveredNamedResults")
	if _, err := ixgo.NewContext(ixgo.ExperimentalSupportGC).RunFile("main.go", src, nil); err != nil {
		t.Fatal(err)
	}
	runArrayMain(t, src)
}

func arrayMainSource(t *testing.T, test string) string {
	t.Helper()
	sources := scriptsFor(scanCorpus(t), "interp_test.go", test, "main")
	if len(sources) != 1 {
		t.Fatalf("got %d main scripts, want 1", len(sources))
	}
	return sources[0]
}

func runArrayMain(t *testing.T, src string) {
	t.Helper()
	p, err := compiler.Compile("main.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		if err := runHosted(t, p, budget, false); err != nil {
			t.Fatalf("ixgo2 budget %d: %v", budget, err)
		}
	}
}
