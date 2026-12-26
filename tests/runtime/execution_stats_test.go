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
