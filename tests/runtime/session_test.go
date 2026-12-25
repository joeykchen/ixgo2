package runtime_test

import (
	"context"
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRetainWorkers(t *testing.T) {
	for _, budget := range []int{1, 1000} {
		for _, keep := range []bool{false, true} {
			held, ready := make(chan struct{}), make(chan struct{})
			starts, done := 0, 0
			p := ixgotest.Compile(t, `
                func hold()
                func wait()
                func worker(){defer finish();hold()}
                func run()int{go worker();wait();return 7}
            `, x.Bindings{
				"hold":   x.Await(func() <-chan struct{} { starts++; close(ready); return held }),
				"wait":   x.Await(func() <-chan struct{} { return ready }),
				"finish": func() { done++ },
			})
			f := ixgotest.Func(t, p, "run")
			f.KeepWorkers = keep
			f.Budget = budget
			resume := func(v x.Value, err error) (x.Value, error) {
				for n := 0; err == x.ErrBudget && n < 100; n++ {
					if len(v.Results()) != 0 {
						t.Fatalf("budget suspension returned %v", v)
					}
					v, err = f.Resume()
				}
				return v, err
			}
			v, err := resume(f.Call())
			if err != nil || v.Int() != 7 || done != 0 || starts != 1 || f.WorkersPending() != keep {
				t.Fatalf("budget=%d keep=%v got %v %v, starts=%d done=%d", budget, keep, v, err, starts, done)
			}
			if keep {
				if _, err := f.Call(); err != x.ErrBusy {
					t.Fatalf("busy: %v", err)
				}
				if v, err := resume(f.Resume()); err != x.ErrWouldBlock || len(v.Results()) != 0 {
					t.Fatalf("blocked: %v %v", v, err)
				}
				close(held)
				if v, err := resume(f.Resume()); err != nil || len(v.Results()) != 0 || done != 1 || starts != 1 {
					t.Fatalf("finish %v %v done=%d starts=%d", v, err, done, starts)
				}
			}
			if _, err := f.Resume(); err != x.ErrIdle || f.WorkersPending() {
				t.Fatalf("idle: %v", err)
			}
		}
	}
}

func TestWorkerTermination(t *testing.T) {
	p := ixgotest.Compile(t, `import ("os";"runtime")
        func run(n int)int{
            go func(){
                switch n{
                case 1:panic(9)
                case 2:runtime.Goexit()
                case 3:os.Exit(7)
                case 4:go func(){pause()}()
                }
            }()
            return n
        }
    `, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Func(t, p, "run")
	f.KeepWorkers = true
	for n := 1; n <= 4; n++ {
		if v := ixgotest.Call(t, f, x.Int(n)); v.Int() != n || !f.WorkersPending() {
			t.Fatalf("not retained for %d", n)
		}
		v, err := f.Resume()
		if len(v.Results()) != 0 {
			t.Fatalf("worker %d repeated root result %v", n, v)
		}
		switch n {
		case 1:
			var pe *x.PanicError
			if !errors.As(err, &pe) || pe.Value != 9 {
				t.Fatal(err)
			}
		case 2:
			if err != nil {
				t.Fatal(err)
			}
		case 3:
			var exit *x.ExitError
			if !errors.As(err, &exit) || exit.Code != 7 {
				t.Fatal(err)
			}
		case 4:
			if err != x.ErrYield || !f.WorkersPending() {
				t.Fatal(err)
			}
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.Resume(); err != x.ErrIdle || f.WorkersPending() {
			t.Fatal(err)
		}
	}
}

func TestAwaitContext(t *testing.T) {
	calls := 0
	gate := make(chan struct{}, 1)
	p := ixgotest.Compile(t, "func wait();func run(){go wait()}", x.Bindings{"wait": x.Await(func() <-chan struct{} { calls++; return gate })})
	f := ixgotest.Func(t, p, "run")
	f.KeepWorkers = true
	ixgotest.Call(t, f)
	if _, err := f.Resume(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	gate <- struct{}{}
	if _, err := f.ResumeContext(context.Background()); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	ixgotest.Call(t, f)
	if _, err := f.Resume(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.ResumeContext(ctx); err != context.Canceled || f.WorkersPending() {
		t.Fatal(err)
	}
	if _, err := f.Resume(); err != x.ErrIdle {
		t.Fatal(err)
	}
}

func TestWorkerHostCleanup(t *testing.T) {
	stopped := 0
	p := ixgotest.Compile(t, `
        func wait()
        func visit(func())
        func suspended(){go visit(func(){wait()})}
        func crash(){go bad()}
    `, x.Bindings{
		"visit": func(cb func()) { defer func() { stopped++ }(); cb() },
		"wait":  x.Await(func() <-chan struct{} { return nil }),
		"bad":   func() { panic("host") },
	})
	inst := ixgotest.New(t, p)
	pending := ixgotest.Bind(t, inst, "suspended")
	pending.KeepWorkers = true
	ixgotest.Call(t, pending)
	if _, err := pending.Resume(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	if err := pending.Cancel(); err != nil || stopped != 1 || pending.WorkersPending() {
		t.Fatalf("cancel %v, stopped %d", err, stopped)
	}

	crash := ixgotest.Bind(t, inst, "crash")
	crash.KeepWorkers = true
	crash.PropagateHostPanics = true
	ixgotest.Call(t, crash)
	defer func() {
		if v := recover(); v != "host" {
			t.Fatalf("panic %v", v)
		}
		if _, err := crash.Resume(); err != x.ErrIdle || crash.WorkersPending() {
			t.Fatal(err)
		}
	}()
	_, _ = crash.Resume()
}

func TestAwaitBinding(t *testing.T) {
	for _, sig := range []string{"()", "(int)", "() int"} {
		wait := x.Await(func() <-chan struct{} { return nil })
		if sig == "()" {
			wait = x.Await(nil)
		}
		if _, err := compiler.Compile("wait.go", "package main; func wait"+sig, x.Bindings{"wait": wait}); err == nil {
			t.Errorf("accepted invalid binding for wait%s", sig)
		}
	}
}
