//go:build !race

package runtime_test

import (
	"context"
	"testing"
	"time"
)

func TestCancelableCallAllocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if got := testing.AllocsPerRun(50, measuredIntCall(t, ctx, pollFunc(t), 42)); got != 0 {
		t.Fatalf("cancelable call allocated %g objects", got)
	}
}

func BenchmarkCallContextPoll(b *testing.B) {
	f := pollFunc(b)
	bench := func(name string, ctx context.Context) {
		b.Run(name, func(b *testing.B) {
			call := measuredIntCall(b, ctx, f, 42)
			b.ReportAllocs()
			for b.Loop() {
				call()
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timed, stop := context.WithTimeout(context.Background(), time.Hour)
	defer stop()
	bench("Call", nil)
	bench("Background", context.Background())
	bench("Cancelable", ctx)
	bench("Deadline", timed)
}

func TestDeadlineCallAllocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if got := testing.AllocsPerRun(50, measuredIntCall(t, ctx, pollFunc(t), 42)); got != 0 {
		t.Fatalf("deadline call allocated %g objects", got)
	}
}
