//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedGenerations(t *testing.T) {
	const common = ixgo.SupportMultipleInterp | ixgo.EnableBytecodeDispatch
	t.Run("TestBytecodeReexport", func(t *testing.T) {
		for _, extra := range []ixgo.Mode{0, ixgo.DisableMemo, ixgo.ExperimentalSupportGC | ixgo.EnableGCExecutionPlan} {
			replayGenerations(t, "TestBytecodeReexport", common|extra, func(pair instructionPair) {
				pair.checkLoadedInt("Count", 12)
				pair.checkLoadedInt("Run", 4950, 100)
				pair.checkLoadedInt("Closure", 42)
			})
		}
	})
	t.Run("TestBytecodeRangeFunctionDefers", func(t *testing.T) {
		replayGenerations(t, "TestBytecodeRangeFunctionDefers", ixgo.DisableMemo|ixgo.EnableBytecodeDispatch, func(pair instructionPair) {
			pair.checkLoadedInt("Run", 42)
		})
	})
}

// Re-export the linked programs after mutating the instance. A new
// generation must run init again without capturing any live globals.
func replayGenerations(t *testing.T, fixture string, mode ixgo.Mode, check func(instructionPair)) {
	t.Helper()
	src := symbolSource(t, "bytecode_test.go", fixture)
	original, err := compiler.Compile("generation.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := exportSource(t, "generation.go", src, mode)
	for _, budget := range []int{limit, 1} {
		wire, p := data, original
		for range 3 {
			p = cachedProgram(t, p)
			pair := loadedPair(t, wire, mode, p, budget)
			check(pair)
			wire, _ = exportProgram(t, pair.ref)
		}
	}
}

func (p instructionPair) checkLoadedInt(name string, want int, args ...int) {
	p.t.Helper()
	var input []any
	var values []x.Value
	for _, v := range args {
		input = append(input, v)
		values = append(values, x.Int(v))
	}
	if ref, got := p.run(name, input...), p.call(name, values...).Int(); ref != want || got != want {
		p.t.Fatalf("%s%v: ixgo=%v ixgo2=%v want %d", name, args, ref, got, want)
	}
}
