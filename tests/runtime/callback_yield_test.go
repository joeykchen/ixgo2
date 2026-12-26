package runtime_test

import (
	"context"
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func callbackPanic(fn func()) (v any) {
	defer func() { v = recover() }()
	fn()
	return nil
}

func TestRetainedCallbackYield(t *testing.T) {
	var saved x.HostCallback
	hosts := x.Bindings{"save": x.HostSpec{
		GoFunc: (func(func(int) (int, int)))(nil),
		Invoke: func(f x.CallFrame) { saved = f.Callback(0) },
	}}
	p := ixgotest.Compile(t, `
 var Stop bool
 var Steps int
 func save(func(int)(int,int))
 func install(){
   calls:=0
   save(func(n int)(int,int){
     calls++
     for !Stop { n++; Steps++ }
     return n,calls
   })
 }`, hosts)
	q := ixgotest.Rebind(t, p, hosts)
	for _, prog := range []*x.Program{p, q} {
		i := ixgotest.New(t, prog)
		ctx, cancel := context.WithCancel(context.Background())
		_, err := ixgotest.Bind(t, i, "install").CallContext(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		cb := saved
		var stats x.ExecutionStats
		i.SetExecutionStats(&stats)
		slices, steps := 0, 0
		i.SetCallbackYield(128, func() bool {
			slices++
			n, _ := i.Global("Steps")
			if n.Int() <= steps || n.Int()-steps > 128 {
				t.Fatal("unexpected progress per callback slice", n.Int()-steps)
			}
			steps = n.Int()
			if slices == 2 {
				if err := i.SetGlobal("Stop", x.Bool(true)); err != nil {
					t.Fatal(err)
				}
			}
			return slices <= 2
		})
		// A second instance of the same program still has the default bound.
		ixgotest.Run(t, prog, "install")
		if got := callbackPanic(func() { saved(x.Int(0)) }); got != x.ErrBudget {
			t.Fatal(got)
		}
		out := cb(x.Int(7))
		total, _ := i.Global("Steps")
		if slices != 2 || out[0].Int() != 7+total.Int() || out[1].Int() != 1 {
			t.Fatal(slices, steps, out)
		}
		if stats.BudgetStops != 2 || stats.CallbackYields != 2 || stats.Slices != 3 || stats.Units <= 256 {
			t.Fatal(stats)
		}
		i.SetExecutionStats(nil)
		before := stats
		if again := cb(x.Int(9)); again[0].Int() != 9 || again[1].Int() != 2 || slices != 2 {
			t.Fatal(again, slices)
		}
		if stats != before {
			t.Fatal(stats)
		}
	}
}

func TestCallbackYieldCleanup(t *testing.T) {
	var saved func(int) int
	closed := 0
	p := ixgotest.Compile(t, `
 func save(func(int)int)
 func visit(func())
 var Stop bool
 func run(){visit(func(){for{}})}
 func install(){
   save(func(mode int)int{
     visit(func(){
       if mode==1 {pause()}
       if mode==2 {select{}}
       for !Stop {}
     })
     if mode==3 {panic("payload")}
     return 42
   })
 }`, x.Bindings{
		"save":  func(cb func(int) int) { saved = cb },
		"visit": func(cb func()) { defer func() { closed++ }(); cb() },
		"pause": x.Yield{},
	})
	i := ixgotest.New(t, p)
	ixgotest.Invoke(t, i, "install")
	check := func(mode int, want any) {
		t.Helper()
		before := closed
		got := callbackPanic(func() { saved(mode) })
		if got != want || closed != before+1 {
			t.Fatalf("panic %v, want %v; host cleanups %d", got, want, closed-before)
		}
	}
	n := 0
	i.SetCallbackYield(0, func() bool { n++; return false })
	check(1, x.ErrYield)
	check(2, x.ErrWouldBlock)
	if n != 0 {
		t.Fatal("explicit suspension used the scheduler")
	}
	check(0, x.ErrBudget)
	if n != 1 {
		t.Fatal(n)
	}
	i.SetCallbackYield(0, func() bool { panic("scheduler") })
	check(0, "scheduler")
	before := closed
	i.SetCallbackYield(0, func() bool { runtime.Goexit(); return false })
	done := make(chan struct{})
	go func() {
		defer close(done)
		saved(0)
		t.Error("returned from Goexit")
	}()
	<-done
	if closed != before+1 {
		t.Fatal("Goexit left host parked")
	}
	i.SetCallbackYield(0, nil)
	check(0, x.ErrBudget)
	i.SetCallbackYield(0, func() bool { i.Abort(); return true })
	before = closed
	if got := saved(0); got != 0 || closed != before+1 {
		t.Fatal(got, closed)
	}
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	i.SetCallbackYield(0, func() bool {
		if err := i.SetGlobal("Stop", x.Bool(true)); err != nil {
			t.Fatal(err)
		}
		return true
	})
	check(3, "payload")
	if got := saved(0); got != 42 {
		t.Fatal(got)
	}

	// The same host called synchronously must continue to share its caller's
	// explicit budget. A GoFunc cannot silently opt in to callback resumption.
	i.SetCallbackYield(0, func() bool { panic("unexpected hook") })
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 64
	if _, err := f.Call(); err != x.ErrBudget {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if got := callbackPanic(ixgotest.GoFunc(t, f).(func())); got != x.ErrBudget {
		t.Fatal(got)
	}
}

func TestRetainedCallbackReuse(t *testing.T) {
	var saved []func()
	var nested func()
	h := x.Bindings{
		"save": func(fn func()) { saved = append(saved, fn) },
		"again": func() {
			if fn := nested; fn != nil {
				nested = nil
				fn()
			}
		},
	}
	p := ixgotest.Compile(t, `
func save(func())
func again()
var Count int
func install(n int) {
	save(func(){
		Count=Count*10+n
		again()
		Count=Count*10+n
	})
}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		saved = nil
		i := ixgotest.New(t, q)
		for _, n := range []int{1, 2} {
			ixgotest.Invoke(t, i, "install", x.Int(n))
		}
		i.SetCallbackYield(1, func() bool { return true })
		saved[0]()
		i.SetCallbackYield(0, nil)
		nested = saved[0]
		saved[1]()
		if v, _ := i.Global("Count"); v.Int() != 112112 {
			t.Fatal(v)
		}
		i.SetCallbackYield(1, nil)
		if got := callbackPanic(saved[0]); got != x.ErrBudget {
			t.Fatal(got)
		}
		i.SetCallbackYield(0, nil)
		saved[1]()
	}
}
