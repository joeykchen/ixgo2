package runtime_test

import (
	"syscall/js"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Time delivery of a JS timer queued just before the call. A retained
// callback renews its budget inline. A bound callback can return control
// to the event loop at the first suspension and finish on the next turn.
func callbackTurn(t testing.TB) func(retained bool) time.Duration {
	var cb x.HostCallback
	var fn *x.Func
	p := ixgotest.Compile(t, `
	func install() {
		save(func(limit int) int {
			n := 0
			for i := 0; i < limit; i++ { if even(i) { n++ } }
			return n
		})
	}`, x.Bindings{
		"even": func(i int) bool { return i&1 == 0 },
		"save": x.HostFunc[func(func(int) int)](func(f x.CallFrame) {
			var err error
			fn, err = f.BindCallback(0)
			if err != nil {
				panic(err)
			}
			cb = f.Callback(0)
		}),
	})
	inst := ixgotest.New(t, p)
	ixgotest.Invoke(t, inst, "install")
	t.Cleanup(func() {
		if err := fn.Release(); err != nil {
			t.Error(err)
		}
	})
	fn.Budget = 4096
	polled := false
	inst.SetCallbackYield(fn.Budget, func() bool { polled = true; return true })
	turn := make(chan time.Time, 1)
	timer := js.FuncOf(func(js.Value, []js.Value) any { turn <- time.Now(); return nil })
	t.Cleanup(timer.Release)
	return func(retained bool) time.Duration {
		const limit = 100_000
		polled = false
		var v x.Value
		var err error
		start := time.Now()
		js.Global().Call("setTimeout", timer, 0)
		if retained {
			v = cb(x.Int(limit))[0]
		} else {
			v, err = fn.Call(x.Int(limit))
		}
		if len(turn) != 0 {
			t.Fatal("timer ran before the first call returned")
		}
		stamp := <-turn
		if !retained && err != x.ErrBudget {
			t.Fatalf("first call returned %v, want ErrBudget", err)
		}
		for err == x.ErrBudget {
			v, err = fn.Resume()
		}
		if err != nil || v.Int() != limit/2 || polled != retained {
			t.Fatalf("result=%v err=%v polled=%t retained=%t", v, err, polled, retained)
		}
		return stamp.Sub(start)
	}
}

func TestCallbackTurn(t *testing.T) {
	run := callbackTurn(t)
	run(true)
	run(false)
}

func BenchmarkCallbackTurn(b *testing.B) {
	for _, mode := range []string{"Retained", "Resume"} {
		b.Run(mode, func(b *testing.B) {
			run := callbackTurn(b)
			var lag time.Duration
			for b.Loop() {
				lag += run(mode == "Retained")
			}
			b.ReportMetric(float64(lag)/float64(b.N), "first-turn-ns/op")
		})
	}
}
