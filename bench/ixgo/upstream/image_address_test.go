//go:build instruction

package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedHostGlobals(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	for _, name := range []string{"TestBytecodeHostBindingProvenance", "TestBytecodeHostLinkname"} {
		t.Run(name, func(t *testing.T) {
			src := symbolSource(t, "bytecode_test.go", name)
			linked := name == "TestBytecodeHostLinkname"
			bindings := func(a, b, g int) (*ixgo.Context, x.Bindings) {
				ctx := ixgo.NewContext(mode)
				h := x.Bindings{}
				if linked {
					registerLinkedHost(ctx, g, a)
					bindLinkedHost(h, g, a)
				} else {
					registerCaptures(a, b, g)
					override := 42
					ctx.RegisterExternal(bindingHost+".G", &override)
					bindCaptures(h, a, b, g)
				}
				return ctx, h
			}
			if !linked {
				defer registerCaptures(1, 2, 10)
			}
			ctx, h := bindings(1, 2, 10)
			p, e := compiler.Compile("main.go", src, h)
			if e != nil {
				t.Fatal(e)
			}
			data, e := x.MarshalBytecode(p)
			if e != nil {
				t.Fatal(e)
			}
			ref := loadContext(t, ctx, src)
			wire, _ := exportProgram(t, ref)
			for _, item := range [][3]int{{1, 2, 10}, {3, 5, 31}} {
				a, b, g := item[0], item[1], item[2]
				for _, budget := range []int{limit, 1} {
					ctx, h := bindings(a, b, g)
					q, err := (x.LoadOptions{}).LoadBytecode(data, h)
					if err != nil {
						t.Fatal(err)
					}
					pair := linkedPair(t, wire, ctx, budget == limit, q, budget)
					if linked {
						want := []any{g, 10, a}
						if got, r := pair.call("Run").Interface(), pair.run("Run"); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(r, ixgo.Tuple(want)) {
							t.Fatal(got, r, want)
						}
					} else {
						for fn, want := range map[string]int{"Run": 10*a + 2*b, "Global": 2 * g} {
							if got, r := pair.call(fn).Int(), pair.run(fn); got != want || r != want {
								t.Fatal(fn, got, r, want)
							}
						}
					}
				}
			}
		})
	}
}
