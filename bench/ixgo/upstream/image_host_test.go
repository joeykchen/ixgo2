//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedDirectHosts(t *testing.T) {
	for _, name := range []string{"TestStaticPackageCallUsesDirectCall", "TestContextOverrideSkipsStaticDirectCall", "TestStaticDirectCallUsesRegisteredSelector"} {
		t.Run(name, func(t *testing.T) {
			src := symbolSource(t, "direct_call_test.go", name)
			const mode = ixgo.EnableBytecodeDispatch | ixgo.DisableMemo
			op := directOps[name]
			ctx := ixgo.NewContext(mode)
			defer installDirect(ctx, name, op)()
			ref := loadContext(t, ctx, src)
			p, err := compiler.Compile("direct.go", src, x.Bindings{directKey: selector})
			if err != nil {
				t.Fatal(err)
			}
			for _, budget := range []int{limit, 1} {
				data, e := x.MarshalBytecode(p)
				if e != nil {
					t.Fatal(e)
				}
				calls := 0
				h := x.Bindings{directKey: func(a, b int) int { calls++; return op(a, b) }}
				p, err = (x.LoadOptions{}).LoadBytecode(data, h)
				if err != nil {
					t.Fatal(err)
				}
				i, e := p.New()
				if e != nil {
					t.Fatal(e)
				}
				pair := instructionPair{t, ref, i, budget}
				pair.run("main")
				pair.call("main")
				if calls != 1 {
					t.Fatal("calls", calls)
				}
			}
		})
	}
}
