//go:build instruction

package upstream

import (
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedNumericSliceEdges(t *testing.T) {
	replayLoadedSource(t, "instruction_test.go", "TestBytecodeNumericSliceEdges", func(pair instructionPair) {
		check := func(name string, want int, values ...x.Value) {
			t.Helper()
			args := make([]any, len(values))
			for i, v := range values {
				args[i] = v.Interface()
			}
			got, ref := pair.call(name, values...).Int(), pair.run(name, args...)
			if got != ref || got != want {
				t.Fatalf("%s(%v) budget %d: got %d, ixgo %v, want %d", name, args, pair.budget, got, ref, want)
			}
		}
		check("Run", 3, x.Int(0))
		check("Run", 25, x.Int(4))
		check("Bounds", 42, x.Int(-1))
		check("Bounds", 42, x.Int(2))
		check("Unsigned", 43, x.Uint64(1<<63))
		check("NilArray", 44)
		check("Text", 101)
		check("Nil", 0)

		// In-range indexes must reach the original read.
		check("Bounds", 1, x.Int(0))
		check("Unsigned", 2, x.Uint64(1))
	})
}
