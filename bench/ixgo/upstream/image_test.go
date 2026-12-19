//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func loadedPair(t *testing.T, wire []byte, mode ixgo.Mode, p *x.Program, budget int) instructionPair {
	t.Helper()
	return linkedPair(t, wire, ixgo.NewContext(mode), true, p, budget)
}
func linkedPair(t *testing.T, wire []byte, ctx *ixgo.Context, validate bool, p *x.Program, budget int) instructionPair {
	t.Helper()
	ref, err := readProgram(wire, validate)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ref.UnsafeRelease)
	if err = ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	inst, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return instructionPair{t, ref, inst, budget}
}

func TestReplayLoadedIndependentBytecode(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch | ixgo.SupportMultipleInterp
	src := symbolSource(t, "bytecode_test.go", "TestBytecodeRepeatedLoad")
	wire, _ := exportSource(t, "independent.go", src, mode)
	p, err := compiler.Compile("independent.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := cachedProgram(t, p), cachedProgram(t, p)
	for _, budget := range []int{limit, 1} {
		pairs := []instructionPair{loadedPair(t, wire, mode, a, budget), loadedPair(t, wire, mode, b, budget)}
		for j, id := range []int{0, 0, 1, 0, 1} {
			want := pairs[id].run("Run")
			if got := pairs[id].call("Run").Int(); got != want || got != []int{1, 2, 1, 3, 2}[j] {
				t.Fatal(id, want, got)
			}
		}
	}
}

func replayLoadedSource(t *testing.T, path, fixture string, check func(instructionPair)) {
	t.Helper()
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	checkLoadedScript(t, "script.go", symbolSource(t, path, fixture), mode, check)
}

func checkLoadedScript(t *testing.T, file, src string, m ixgo.Mode, check func(instructionPair)) {
	t.Helper()
	data, _ := exportSource(t, file, src, m)
	p, err := compiler.Compile(file, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p = cachedProgram(t, p)
	for _, budget := range []int{limit, 1} {
		check(loadedPair(t, data, m, p, budget))
	}
}
