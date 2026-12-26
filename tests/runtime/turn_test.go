package runtime_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestTurnDeadline(t *testing.T) {
	p := ixgotest.Compile(t, `
 var N int
 func work(n int)int{
  delay()
  for N<n{ N++ }
  pause()
  return N
 }`, x.Bindings{"delay": func() { time.Sleep(2 * time.Second) }, "pause": x.Yield{}})
	synctest.Test(t, func(t *testing.T) {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "work")
		var stats x.ExecutionStats
		i.SetExecutionStats(&stats)
		// The fake clock reaches the deadline inside a host call. Let
		// the slice finish before suspending, then resume without a deadline.
		// Pausing exclusive accounting must not suspend the real deadline.
		stats.SetTimingPaused(true)
		deadline := time.Now().Add(time.Second)
		if _, err := f.CallUntil(time.Now(), x.Int(20_000)); err != x.ErrBudget || stats.Units != 0 {
			t.Fatal(err, stats)
		}
		if _, err := f.CallUntil(deadline, x.Int(1)); err != x.ErrBusy {
			t.Fatal(err)
		}
		if _, err := f.ResumeUntil(deadline); err != x.ErrBudget || stats.Slices != 1 || stats.BudgetStops != 2 || stats.Exclusive.Total() != 0 {
			t.Fatal(err, stats)
		}
		if n, _ := i.Global("N"); n.Int() <= 0 || n.Int() >= 20_000 {
			t.Fatal(n)
		}
		if _, err := f.Resume(); err != x.ErrYield {
			t.Fatal(err)
		}
		if v, err := f.ResumeUntil(time.Now().Add(time.Minute)); err != nil || v.Int() != 20_000 {
			t.Fatal(v, err)
		}
	})
}

func TestTurnBudgetAndBlock(t *testing.T) {
	p := ixgotest.Compile(t, `var N int; func read(in chan int)int{ N++; return <-in }`, nil)
	f := ixgotest.Func(t, p, "read")
	d := time.Now().Add(time.Hour)
	f.Budget = 1
	ch := make(chan int)
	if _, err := f.CallUntil(d, x.Chan(ch)); err != x.ErrBudget {
		t.Fatal(err)
	}
	f.Budget = x.DefaultBudget
	if _, err := f.ResumeUntil(d); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.ResumeContext(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := f.ResumeUntil(d); err != x.ErrIdle {
		t.Fatal(err)
	}
}
