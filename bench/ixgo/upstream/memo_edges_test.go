package upstream

import (
	"math"
	"sync"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Replay observable effects of the original recursive inputs. Each script
// runs in its own instance, sharing only the immutable compiled program.
func TestReplayMemoEdges(t *testing.T) {
	report := scanCorpus(t)
	compile := func(t *testing.T, name string) (string, func() *x.Instance) {
		t.Helper()
		src := scriptsFor(report, "interp_memo_test.go", "TestInterpreterMemo"+name, "main")
		if len(src) != 1 {
			t.Fatalf("%s has %d sources", name, len(src))
		}
		p, err := (compiler.Options{Memoize: true}).CompileFiles(map[string]string{"memo.go": src[0]}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return src[0], func() *x.Instance {
			t.Helper()
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			return i
		}
	}
	t.Run("Safety", func(t *testing.T) {
		src, newVM := compile(t, "Safety")
		for _, budget := range []int{limit, 1} {
			p := instructionPair{t, loadReference(t, src), newVM(), budget}
			if !math.IsNaN(p.run("zero", 1.0).(float64)) || !math.IsNaN(p.call("zero", x.Float(1)).Float()) {
				t.Fatal("signed zero")
			}
			for range 2 {
				p.panic("divide", "divide", "divide by zero", []any{2}, x.Int(2))
			}
			p.run("effects", 5)
			p.call("effects", x.Int(5))
			if p.run("get") != 15 || p.call("get").Int() != 15 {
				t.Fatal("lost writes")
			}
		}
	})
	t.Run("Concurrent", func(t *testing.T) {
		src, newVM := compile(t, "Concurrent")
		want, err := loadReference(t, src).RunFunc("f", 20)
		if err != nil || want != 6765 {
			t.Fatal(want, err)
		}
		var wg sync.WaitGroup
		for j := range 4 {
			fn, err := newVM().Bind("f")
			if err != nil {
				t.Fatal(err)
			}
			budget := []int{limit, 1}[j%2]
			wg.Go(func() {
				for range 10 {
					v, err := invoke(fn, budget, x.Int(20))
					if err != nil || v.Interface() != want {
						t.Errorf("got=%v err=%v want=%v", v, err, want)
					}
				}
			})
		}
		wg.Wait()
	})
	t.Run("FunctionHooks", func(t *testing.T) {
		src, newVM := compile(t, "HooksAndTracing")
		ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
		observed, want := 0, 0
		ctx.SetFuncHook(func(*ixgo.FuncInfo) { want++ }, nil)
		p := instructionPair{t, loadContext(t, ctx, src), newVM(), 1}
		p.vm.SetFuncHook(func(x.DebugInfo) { observed++ }, nil)
		want = 0
		if p.run("f", 5) != 5 || p.call("f", x.Int(5)).Int() != 5 || want != 15 || observed != want {
			t.Fatal("recursive call count", observed, want)
		}
	})
}
