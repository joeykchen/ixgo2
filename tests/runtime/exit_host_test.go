package runtime_test

import (
	"context"
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Run a real host Goexit on a private goroutine, including after a budget
// suspension. The same handle must be immediately callable again.
func TestHostGoexitCleanup(t *testing.T) {
	var stopped int
	h := x.Bindings{
		"end":  runtime.Goexit,
		"pass": func(child func()) { defer func() { stopped++ }(); child() },
	}
	p := ixgotest.Compile(t, `
 import "iter"
 func leave(){ defer end() }
 func plain(stop bool)int{ if stop { leave() }; return 42 }
 func parked(stop bool)int{ if stop { pass(leave) }; return 42 }
 func nested(stop bool)int{
   if stop {
     next,finish:=iter.Pull(func(yield func(int)bool){leave()})
     defer finish()
     next()
   }
   return 42
 }`, h)
	q := ixgotest.Rebind(t, p, h)
	for _, prog := range []*x.Program{p, q} {
		for _, name := range []string{"plain", "parked", "nested"} {
			for _, budget := range []int{1, 1000} {
				i := ixgotest.New(t, prog)
				f := ixgotest.Bind(t, i, name)
				var depth int
				if budget == 1 {
					i.SetFuncHook(func(x.DebugInfo) { depth++ }, func(x.DebugInfo) { depth-- })
				}
				stopped = 0
				f.Budget = budget
				returned := false
				done := make(chan struct{})
				go func() {
					defer close(done)
					ctx := context.Background()
					_, err := f.CallContext(ctx, x.Bool(true))
					for err == x.ErrBudget {
						_, err = f.ResumeContext(ctx)
					}
					returned = true
				}()
				<-done
				if returned || len(f.Stack()) != 0 || depth != 0 || (name == "parked" && stopped != 1) {
					t.Fatalf("%s budget %d: returned %t, stack %d, hook depth %d, stopped %d", name, budget, returned, len(f.Stack()), depth, stopped)
				}
				if _, err := f.Resume(); err != x.ErrIdle {
					t.Fatal(err)
				}
				f.Budget = 1000
				if got := ixgotest.Call(t, f, x.Bool(false)); got.Int() != 42 {
					t.Fatal(got)
				}
				if err := f.Release(); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
