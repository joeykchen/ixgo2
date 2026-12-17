//go:build instruction

package upstream

import "testing"

func TestReplayLoadedDirectClosures(t *testing.T) {
	replayLoadedSource(t, "instruction_test.go", "TestDirectClosureMaterialization", func(p instructionPair) {
		p.checkLoadedInt("Direct", 15, 10)
		p.checkLoadedInt("UseEscape", 7)
		p.checkLoadedInt("Stored", 16, 8)
		p.checkLoadedInt("Passed", 9, 9)
		p.checkLoadedInt("Deferred", 11, 11)
		p.checkLoadedInt("Goroutine", 12, 12)
	})
}
