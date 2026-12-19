//go:build instruction

package upstream

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Run every generated function from source and independently loaded bytecode.
func TestReplayLoadedFunctions(t *testing.T) {
	loadInputs(t, "bytecode_test.go", "BenchmarkBytecodeLoading", []int{10, 100, 500}, func(size int, src string) {
		t.Run(fmt.Sprint(size), func(t *testing.T) { checkLoadedFunctions(t, src, size) })
	})
}

func checkLoadedFunctions(t *testing.T, src string, size int) {
	const file = "load_bench.go"
	const mode = ixgo.EnableBytecodeDispatch
	data, link := exportSource(t, file, src, mode)
	unchecked, err := ixgo.ReadBytecode(bytes.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	p, err := compiler.Compile(file, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded := cachedProgram(t, p)
	check := func(candidate *x.Program, name string, m ixgo.Mode, load diagnosticLoader) {
		t.Run(name, func(t *testing.T) {
			ref, err := load(ixgo.NewContext(m))
			if err != nil {
				t.Fatal(err)
			}
			defer ref.UnsafeRelease()
			if err = ref.RunInit(); err != nil {
				t.Fatal(err)
			}
			for _, budget := range []int{limit, 1} {
				inst, err := candidate.New()
				if err != nil {
					t.Fatal(err)
				}
				pair := instructionPair{t, ref, inst, budget}
				for j := range size {
					name := fmt.Sprintf("F%d", j)
					arg := 2*j - size
					want := pair.run(name, arg)
					got := pair.call(name, x.Int(arg)).Interface()
					if want != arg+45 || got != want {
						t.Fatalf("%s(%d) budget=%d: got %v ixgo %v want %d", name, arg, budget, got, want, arg+45)
					}
				}
			}
		})
	}
	source := func(ctx *ixgo.Context) (*ixgo.Interp, error) { return ctx.LoadInterp(file, src) }
	check(p, "stack", 0, source)
	check(p, "source", mode, source)
	check(loaded, "bytecode", mode, readProgram(data, true))
	check(loaded, "bytecode-unchecked", mode, readProgram(data, false))
	check(loaded, "link", mode, link)
	check(loaded, "link-unchecked", mode, unchecked.Load)
}
