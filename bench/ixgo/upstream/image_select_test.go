//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedSelect(t *testing.T) {
	t.Run("TestPR598SelectNilSendGC", func(t *testing.T) {
		src := symbolSource(t, "instruction_test.go", "TestPR598SelectNilSendGC")
		const gc = ixgo.ExperimentalSupportGC | ixgo.EnableGCExecutionPlan
		ref := loadContext(t, ixgo.NewContext(ixgo.EnableInstructionExecution|gc), src)
		want, err := ref.RunFunc("Run")
		if err != nil || want != true {
			t.Fatal(want, err)
		}
		checkLoadedScript(t, "select_gc.go", src, ixgo.EnableBytecodeDispatch|gc, func(pair instructionPair) {
			if got := pair.call("Run").Bool(); got != want || got != pair.run("Run") {
				t.Fatal(got)
			}
		})
	})
	t.Run("static.go", func(t *testing.T) {
		src := symbolSource(t, "testdata/static.go", "testdataTests")
		checkLoadedScript(t, "static.go", src, ixgo.DisableMemo|ixgo.EnableBytecodeDispatch, func(pair instructionPair) {
			pair.run("main")
			pair.call("main")
			if got := pair.call("bug7840").Bool(); got || got != pair.run("bug7840") {
				t.Fatal(got)
			}
			// bug7022 has two nil channels. Avoid a permanently blocked
			// reference goroutine. ixgo2 must report the stall and allow cancellation.
			if _, err := instructionCall(t, pair.vm, pair.budget, "bug7022"); err != x.ErrWouldBlock {
				t.Fatal(err)
			}
		})
	})
}
