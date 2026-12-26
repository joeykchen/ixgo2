//go:build !race

package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestCancelableCallAllocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timed, stop := context.WithTimeout(context.Background(), time.Hour)
	defer stop()
	f := pollFunc(t)
	for _, c := range []context.Context{ctx, timed} {
		if got := testing.AllocsPerRun(50, measuredIntCall(t, c, f, 42)); got != 0 {
			t.Fatalf("call with %T allocated %g objects", c, got)
		}
	}
}

func BenchmarkCallContextPoll(b *testing.B) {
	benchmarkContextPoll(b, pollFunc(b), 42)
}

// Exercise the post-host check many times per scheduler entry.
func BenchmarkHostContextPoll(b *testing.B) {
	p := ixgotest.Compile(b, `
	func work(n int) int {
		sum := 0
		for j := 0; j < n; j++ { sum += next(j) }
		return sum
	}`, x.Bindings{"next": func(j int) int { return j + 1 }})
	benchmarkContextPoll(b, ixgotest.Func(b, p, "work"), 128*129/2, x.Int(128))
}

func benchmarkContextPoll(b *testing.B, f *x.Func, want int, args ...x.Value) {
	bench := func(name string, ctx context.Context) {
		b.Run(name, func(b *testing.B) {
			call := measuredIntCall(b, ctx, f, want, args...)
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
