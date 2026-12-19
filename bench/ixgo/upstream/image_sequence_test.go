//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
)

func TestReplayLoadedSliceBoundaries(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	const file = "slice.go"
	src := symbolSource(t, "bytecode_test.go", "TestBytecodeSliceBoundaryRegisters")
	wire, _ := exportSource(t, file, src, mode)
	p, err := compiler.Compile(file, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		p = cachedProgram(t, p)
		pair := loadedPair(t, wire, mode, p, budget)
		got := pair.call("Run").Interface()
		ref := pair.run("Run")
		if got != ref || got != [6]string{"abcd", "abcd", "", "", "bc", "cd"} {
			t.Fatal(got, ref)
		}
	}
}
