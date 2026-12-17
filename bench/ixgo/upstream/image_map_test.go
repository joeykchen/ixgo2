//go:build instruction

package upstream

import "testing"

func TestReplayLoadedMapRange(t *testing.T) {
	replayLoadedSource(t, "instruction_test.go", "TestInstructionExclusiveBackend", func(pair instructionPair) {
		if got, ref := pair.call("Run").Int(), pair.run("Run"); got != 8 || got != ref {
			t.Fatal(got, ref)
		}
	})
}
