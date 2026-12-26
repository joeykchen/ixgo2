package runtime_test

import (
	"context"
	"testing"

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
