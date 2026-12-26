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
// to the event loop at the first suspension. Compare draining the remaining
// work at once with periodically returning to the event loop again.
func callbackTurn(t testing.TB) func(mode string) (time.Duration, time.Duration) {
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
		if err := fn.Cancel(); err != nil {
			t.Error(err)
		}
		if err := fn.Release(); err != nil {
			t.Error(err)
		}
	})
	const budget = 4096
	polled := false
	inst.SetCallbackYield(budget, func() bool { polled = true; return true })
	turn := make(chan time.Time, 1)
	timer := js.FuncOf(func(js.Value, []js.Value) any { turn <- time.Now(); return nil })
	t.Cleanup(timer.Release)
	return func(mode string) (time.Duration, time.Duration) {
		const limit = 100_000
		retained := mode == "Retained"
		polled = false
		fn.Budget = budget
		var v x.Value
		var err error
		start := time.Now()
		js.Global().Call("setTimeout", timer, 0)
		if retained {
			v = cb(x.Int(limit))[0]
		} else {
			v, err = fn.Call(x.Int(limit))
		}
		longest := time.Since(start)
		if len(turn) != 0 {
			t.Fatal("timer ran before the first call returned")
		}
		stamp := <-turn
		if !retained && err != x.ErrBudget {
			t.Fatalf("first call returned %v, want ErrBudget", err)
		}
		// Cooperative and Deadline allow the same maximum work per turn.
		// Both the batch size and the time target are benchmark parameters.
		const batch = 16
		if mode == "Deadline" {
			fn.Budget *= batch
		}
		yielded := false
		for err == x.ErrBudget {
			before := time.Now()
			if mode == "Deadline" {
				v, err = fn.ResumeUntil(before.Add(time.Millisecond))
			} else {
				for n := 0; err == x.ErrBudget && (mode == "Resume" || n < batch); n++ {
					v, err = fn.Resume()
				}
			}
			longest = max(longest, time.Since(before))
			if err == x.ErrBudget {
				js.Global().Call("setTimeout", timer, 0)
				<-turn
				yielded = true
			}
		}
		if yielded != (mode == "Cooperative" || mode == "Deadline") {
			t.Fatalf("unexpected extra turn for %s: %t", mode, yielded)
		}
		if err != nil || v.Int() != limit/2 || polled != retained {
			t.Fatalf("result=%v err=%v polled=%t retained=%t", v, err, polled, retained)
		}
		return stamp.Sub(start), longest
	}
}

var callbackModes = []string{"Retained", "Resume", "Cooperative", "Deadline"}

func TestCallbackTurn(t *testing.T) {
	run := callbackTurn(t)
	for _, mode := range callbackModes {
		run(mode)
	}
}

func BenchmarkCallbackTurn(b *testing.B) {
	for _, mode := range callbackModes {
		b.Run(mode, func(b *testing.B) {
			run := callbackTurn(b)
			var lag, worst time.Duration
			for b.Loop() {
				first, longest := run(mode)
				lag += first
				worst += longest
			}
			b.ReportMetric(float64(worst)/float64(b.N), "longest-turn-ns/op")
			b.ReportMetric(float64(lag)/float64(b.N), "first-turn-ns/op")
		})
	}
}
