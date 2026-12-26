package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Simulate a delayed timer. Deadline reports a valid zero timestamp.
type overdueContext struct {
	context.Context
	calls int
}

func (c *overdueContext) Deadline() (time.Time, bool) {
	c.calls++
	return time.Time{}, true
}

func TestPollDeadline(t *testing.T) {
	p := ixgotest.Compile(t, "func run() int { return 42 }", nil)
	f := ixgotest.Func(t, p, "run")
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &overdueContext{Context: base}
	if _, err := f.CallContext(ctx); err != context.DeadlineExceeded || ctx.calls != 1 {
		t.Fatal(err, ctx.calls)
	}
	cancel()
	if _, err := f.CallContext(ctx); err != context.Canceled || ctx.calls != 2 {
		t.Fatal(err, ctx.calls)
	}
	if v, err := f.Call(); err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
}

func TestReentrantCallContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var inner *x.Func
	effects := 0
	p := ixgotest.Compile(t, `
		func outer() { enter(); effect() }
		func inner() { effect() }
	`, x.Bindings{
		"enter": func() {
			cancel()
			if _, err := inner.CallContext(context.Background()); err != nil {
				t.Error(err)
			}
		},
		"effect": func() { effects++ },
	})
	i := ixgotest.New(t, p)
	inner = ixgotest.Bind(t, i, "inner")
	outer := ixgotest.Bind(t, i, "outer")
	if _, err := outer.CallContext(ctx); err != context.Canceled || effects != 1 {
		t.Fatal(err, effects)
	}
}

func TestCancelableCallAllocation(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, "func run() int { return 42 }", nil), "run")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if got := testing.AllocsPerRun(50, func() {
		if v, err := f.CallContext(ctx); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}); got != 0 {
		t.Fatalf("cancelable call allocated %g objects", got)
	}
}

func BenchmarkCallContextPoll(b *testing.B) {
	f := ixgotest.Func(b, ixgotest.Compile(b, "func run() int { return 42 }", nil), "run")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timed, stop := context.WithTimeout(context.Background(), time.Hour)
	defer stop()
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"Call", nil},
		{"Background", context.Background()},
		{"Cancelable", ctx},
		{"Deadline", timed},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if v, err := f.CallContext(tc.ctx); err != nil || v.Int() != 42 {
					b.Fatal(v, err)
				}
			}
		})
	}
}
