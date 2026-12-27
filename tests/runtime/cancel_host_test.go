package runtime_test

import (
	"context"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestCancelAtHostBoundary(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"ordinary", "stop(); effect()"},
		{"scalar", "return number(number(1,2),3)"},
		{"static", "cancelStatic(); effect()"},
		{"context", "visitContext(false); visitContext(true); effect()"},
		{"yield", "stop(); yield()"},
		{"worker", "go func(){ stop(); effect() }(); select{}"},
		{"callback", "visit(func(){ stop(); effect() }); effect()"},
		{"enter", "enter(func(){ effect() })"},
		{"async", "wait(); effect()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, budget := range []int{1, x.DefaultBudget} {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var stops, effects int
				stop := func() { stops++; cancel() }
				done := make(chan struct{})
				close(done)
				b := x.Bindings{
					"stop": stop, "effect": func() { effects++ }, "yield": x.Yield{},
					"number":       func(x, y int) int { stop(); return x + y },
					"cancelStatic": x.HostFunc[func()](func(x.CallFrame) { stop() }),
					"visitContext": x.HostFuncWithContext[func(bool)](func(_ any, f x.CallFrame) {
						if f.Bool(0) {
							stop()
						}
					}),
					"visit": func(fn func()) { fn(); effects++ },
					"enter": func(fn func()) { stop(); fn() },
					"wait":  x.HostAsync[func()](func(frame x.CallFrame) { stop(); frame.Suspend(done, func(x.CallFrame) { effects++ }) }),
				}
				p := ixgotest.Compile(t, "func run() int { "+tc.body+"; return 42 }", b)
				f := ixgotest.Func(t, p, "run")
				f.Budget = budget
				v, err := f.CallContext(ctx)
				for i := 0; err == x.ErrBudget && i < 100 && stops == 0; i++ {
					v, err = f.ResumeContext(ctx)
				}
				if err != context.Canceled || len(v.Results()) != 0 || stops != 1 || effects != 0 || len(f.Stack()) != 0 {
					t.Fatalf("budget %d: got %v, %v; stops=%d effects=%d stack=%d", budget, v, err, stops, effects, len(f.Stack()))
				}
				if _, err = f.Resume(); err != x.ErrIdle {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCancelInTracker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clears, effects := 0, 0
	tracker := x.NewExecutionTracker(func(e x.ExecutionPosition) {
		if e.Clear {
			clears++
			return
		}
		cancel()
	}, x.ExecutionOptions{})
	defer tracker.Close()
	i := trackedProgram(t, tracker, "func run(){ effect() }", x.Bindings{"effect": func() { effects++ }})
	f := ixgotest.Bind(t, i, "run")
	if _, err := f.CallContext(ctx); err != context.Canceled || effects != 0 || clears != 1 {
		t.Fatalf("got %v, effects=%d clears=%d", err, effects, clears)
	}
}

func TestCancelContextLifetime(t *testing.T) {
	effects := 0
	p := ixgotest.Compile(t, "func run() int { yield(); effect(); return 42 }", x.Bindings{
		"yield": x.Yield{}, "effect": func() { effects++ },
	})
	f := ixgotest.Func(t, p, "run")
	ctx, cancel := context.WithCancel(context.Background())
	_, err := f.CallContext(ctx)
	cancel()
	if err != x.ErrYield {
		t.Fatal(err)
	}
	if v, err := f.Resume(); err != nil || v.Int() != 42 || effects != 1 {
		t.Fatalf("old context affected resume: %v %v %d", v, err, effects)
	}
	expired := &overdueContext{Context: context.Background()}
	for _, tc := range []struct {
		ctx  context.Context
		want error
	}{{ctx, context.Canceled}, {expired, context.DeadlineExceeded}} {
		if _, err = f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if _, err = f.ResumeContext(tc.ctx); err != tc.want || effects != 1 || len(f.Stack()) != 0 {
			t.Fatalf("canceled resume: %v %d", err, effects)
		}
	}
	if expired.calls != 1 {
		t.Fatalf("resume read the deadline %d times", expired.calls)
	}
}

func TestCancelOnFunctionLeave(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	i := ixgotest.New(t, ixgotest.Compile(t, "func run() int { return 42 }", nil))
	i.SetFuncHook(nil, func(x.DebugInfo) { cancel() })
	f := ixgotest.Bind(t, i, "run")
	if v, err := f.CallContext(ctx); err != context.Canceled || len(v.Results()) != 0 {
		t.Fatalf("published a canceled result: %v %v", v, err)
	}
	if v, err := f.Call(); err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
}
