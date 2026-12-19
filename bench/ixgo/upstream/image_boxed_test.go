//go:build instruction

package upstream

import (
	"bytes"
	"io"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedBoxedHosts(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	for _, tt := range []struct{ file, name string }{{"interp_test.go", "TestOpIf"}, {"xgobuild/build_test.go", "TestXGo"}} {
		t.Run(tt.name, func(t *testing.T) {
			src := symbolSource(t, tt.file, tt.name)
			wire, _ := exportSource(t, "print.go", src, mode)
			p, e := compiler.Compile("print.go", src, x.PrintBindings(io.Discard))
			if e != nil {
				t.Fatal(e)
			}
			ctx := ixgo.NewContext(mode)
			ctx.SetPrintOutput(&referenceOutput)
			ref, e := readProgram(wire, true)(ctx)
			if e != nil {
				t.Fatal(e)
			}
			defer ref.UnsafeRelease()
			if e = ref.RunInit(); e != nil {
				t.Fatal(e)
			}
			for _, budget := range []int{limit, 1} {
				data, e := x.MarshalBytecode(p)
				if e != nil {
					t.Fatal(e)
				}
				var out bytes.Buffer
				p, e = (x.LoadOptions{}).LoadBytecode(data, x.PrintBindings(&out))
				if e != nil {
					t.Fatal(e)
				}
				referenceOutput.Reset()
				i, e := p.New()
				if e != nil {
					t.Fatal(e)
				}
				pair := instructionPair{t, ref, i, budget}
				pair.run("main")
				pair.call("main")
				if out.Len() == 0 || out.String() != referenceOutput.String() {
					t.Fatalf("%d: got %q want %q", budget, out.String(), referenceOutput.String())
				}
			}
		})
	}
}
