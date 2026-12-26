package runtime_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Release the script's blocked receive once the scheduler starts waiting.
type releaseOnWait struct {
	context.Context
	ready chan int
}

func (c releaseOnWait) Done() <-chan struct{} {
	select {
	case <-c.ready:
	default:
		close(c.ready)
	}
	return nil
}

func TestExecutionStatsWait(t *testing.T) {
	p := ixgotest.Compile(t, `func read(ch chan int) int{return <-ch}`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "read")
	var stats x.ExecutionStats
	i.SetExecutionStats(&stats)
	c := releaseOnWait{context.Background(), make(chan int)}
	if v, err := f.CallContext(c, x.Chan(c.ready)); err != nil || v.Int() != 0 || stats.Waits != 1 || stats.Slices != 2 {
		t.Fatal(v, err, stats)
	}
}

// Compare charged units with a single-instruction trace, including the
// terminating host call in a worker and a scalar host call in a word frame.
func TestExecutionStatsCancellation(t *testing.T) {
	var cancel context.CancelFunc
	p := ixgotest.Compile(t, `
 func direct(){ stop() }
 func worker(){ go direct(); select{} }
 func scalar()int{ return add(1,2) }
 `, x.Bindings{
		"stop": func() { cancel() },
		"add":  func(a, b int) int { cancel(); return a + b },
	})
	for _, name := range []string{"direct", "worker", "scalar"} {
		var steps uint64
		for _, debug := range []bool{true, false} {
			i := ixgotest.New(t, p)
			if debug {
				i.SetDebug(func(x.DebugInfo) { steps++ })
			}
			var stats x.ExecutionStats
			i.SetExecutionStats(&stats)
			var ctx context.Context
			ctx, cancel = context.WithCancel(context.Background())
			_, err := ixgotest.Bind(t, i, name).CallContext(ctx)
			cancel()
			if err != context.Canceled || stats.BudgetStops != 0 || stats.Units != steps || steps == 0 {
				t.Errorf("%s debug=%v: %v, stats %+v, want %d units", name, debug, err, stats, steps)
			}
		}
	}
}

// A retained callback reenters an outer slice. Its yield hook runs another
// script that waits on a channel. All fake time belongs to this outer call.
func TestExclusiveExecutionTimes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const tick = time.Millisecond
		var saved func()
		p := ixgotest.Compile(t, `
			func save(func())
			func work()
			func nested()
			var stop bool
			func read(ch chan int) { <-ch; stop=true }
			func outer() {
				save(func(){ for !stop{}; work() })
				work()
				nested()
			}
		`, x.Bindings{
			"save":   func(f func()) { saved = f },
			"work":   func() { time.Sleep(tick) },
			"nested": func() { saved() },
		})
		i := ixgotest.New(t, p)
		read := ixgotest.Bind(t, i, "read")
		i.SetCallbackYield(64, func() bool {
			time.Sleep(2 * tick)
			ch := make(chan int)
			time.AfterFunc(3*tick, func() { close(ch) })
			if _, err := read.CallContext(context.Background(), x.Chan(ch)); err != nil {
				t.Fatal(err)
			}
			return true
		})
		var s x.ExecutionStats
		i.SetExecutionStats(&s)
		ixgotest.Invoke(t, i, "outer")
		want := x.ExecutionTimes{Slice: 2 * tick, CallbackYield: 2 * tick, Wait: 3 * tick}
		if s.Exclusive != want || s.Exclusive.Total() != 7*tick {
			t.Errorf("exclusive %+v, want %+v", s.Exclusive, want)
		}
		if s.SliceTime != 8*tick || s.WaitTime != 3*tick || s.CallbackYieldTime != 5*tick {
			t.Errorf("inclusive times %+v", s)
		}
	})
}

func TestPausedExecutionTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stats x.ExecutionStats
		var nested *x.Func
		const tick = time.Millisecond
		p := ixgotest.Compile(t, `
			func park()
			func work()
			func nested(){ work() }
			func run(){ work(); park(); work() }
		`, x.Bindings{
			"work": func() { time.Sleep(tick) },
			"park": func() {
				stats.SetTimingPaused(true)
				time.Sleep(2 * tick)
				stats.SetTimingPaused(true)
				if _, err := nested.Call(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * tick)
				stats.SetTimingPaused(false)
				stats.SetTimingPaused(false)
			},
		})
		i := ixgotest.New(t, p)
		i.SetExecutionStats(&stats)
		nested = ixgotest.Bind(t, i, "nested")
		ixgotest.Invoke(t, i, "run")
		if stats.Exclusive.Slice != 2*tick || stats.SliceTime != 9*tick || stats.Slices != 2 {
			t.Fatal(stats)
		}
	})
}
