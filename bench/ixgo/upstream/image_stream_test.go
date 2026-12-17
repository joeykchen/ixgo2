//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
)

func TestReplayLoadedStreams(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		test, pkg string
		want      int
	}{
		// The first fixture overrides a private adapter with a constant.
		// Exercise the unchanged script through both public default adapters.
		{"TestInstructionReviewedInvokeAdapterDestinations", "main", 'a' + 'b' + 'c'},
		{"TestDescriptionInvokeExecution", "invoke", 45},
	} {
		t.Run(tc.test, func(t *testing.T) {
			src := scriptsFor(report, "instruction_test.go", tc.test, tc.pkg)
			if len(src) != 1 {
				t.Fatal(len(src))
			}
			checkLoadedScript(t, "invoke.go", src[0], ixgo.DisableMemo|ixgo.EnableBytecodeDispatch, func(p instructionPair) {
				for range 3 {
					want := p.run("Run")
					if got := p.call("Run").Int(); got != want || got != tc.want {
						t.Fatal(got, want)
					}
				}
			})
		})
	}
}

func TestReplayLoadedStreamReader(t *testing.T) {
	replayLoadedSource(t, "execution_test.go", "TestExternalInvokeAdapterMultiResults", checkExternalReader)
}
