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

func pollFunc(t testing.TB) *x.Func {
	return ixgotest.Func(t, ixgotest.Compile(t, "func run() int { return 42 }", nil), "run")
}

func TestPollDeadline(t *testing.T) {
	f := pollFunc(t)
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
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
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

// A retained worker must use the resume context after its root returns.
func TestWorkerDeadlineLifetime(t *testing.T) {
	held := make(chan struct{})
	done := false
	p := ixgotest.Compile(t, `
	func run() { go func() { hold(); finish() }() }
	`, x.Bindings{
		"hold":   x.Await(func() <-chan struct{} { return held }),
		"finish": func() { done = true },
	})
	f := ixgotest.Func(t, p, "run")
	f.KeepWorkers = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	_, err := f.CallContext(ctx)
	cancel()
	if err != nil || !f.WorkersPending() {
		t.Fatal(err, f.WorkersPending())
	}
	close(held)
	if _, err := f.Resume(); err != nil || !done || f.WorkersPending() {
		t.Fatal(err, done, f.WorkersPending())
	}
}
