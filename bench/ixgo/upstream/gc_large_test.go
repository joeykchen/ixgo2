package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The original size depends on the private maxEagerGCLivenessPCs. Run
// the original builder at an explicit stress size and compare Work across
// both GCs. This does not assert anything about private cache entries.
func TestReplayLargeGCLivenessWork(t *testing.T) {
	const additions = 4096
	body := fixtureBlock(t, "gc_liveness_test.go", "testGCLivenessLargeFunctionIsLazy").List
	src := sourceGenerator(t, body[1:5], "additions int", "source")(additions)
	for _, mode := range []ixgo.Mode{0, ixgo.EnableGCExecutionPlan} {
		load := func(t *testing.T, src string) *ixgo.Interp {
			return loadContext(t, ixgo.NewContext(ixgo.ExperimentalSupportGC|mode), src)
		}
		compareWithReference(t, src, "", load, func(p instructionPair) {
			for _, n := range []int{3, 11, 42} {
				want := 3*n + 1 + additions*(additions-1)/2
				ref := p.run("Work", n)
				got := p.call("Work", x.Int(n)).Int()
				if ref != want || got != want {
					t.Fatalf("mode=%v budget=%d Work(%d): ixgo=%v ixgo2=%v want %d", mode, p.budget, n, ref, got, want)
				}
			}
		})
	}
}
