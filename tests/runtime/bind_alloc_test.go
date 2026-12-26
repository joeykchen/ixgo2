//go:build !race

package runtime_test

import (
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func bindInstance(t testing.TB) *x.Instance {
	return ixgotest.New(t, ixgotest.Compile(t, `
		func word(n int) int { return n+1 }
		func tagged(s string) int { return len(s)+1 }
		func child(s string) int { return tagged(s) }
	`, nil))
}

func TestBoundFirstCallAllocation(t *testing.T) {
	i := bindInstance(t)
	for _, tc := range []struct {
		name      string
		arg       x.Value
		maxAllocs float64
	}{
		{"word", x.Int(3), 0},
		{"tagged", x.String("abc"), 0},
		{"child", x.String("abc"), 1}, // first extension of the tagged register window
	} {
		// The warmup and measured invocation each start with a fresh stack.
		warm := measuredIntCall(t, nil, ixgotest.Bind(t, i, tc.name), 4, tc.arg)
		call := measuredIntCall(t, nil, ixgotest.Bind(t, i, tc.name), 4, tc.arg)
		if got := testing.AllocsPerRun(1, func() {
			warm()
			warm = call
		}); got > tc.maxAllocs {
			t.Fatalf("%s allocated %g objects on the first call", tc.name, got)
		}
		if got := testing.AllocsPerRun(50, call); got != 0 {
			t.Fatalf("%s allocated %g objects per repeated call", tc.name, got)
		}
	}
}

func BenchmarkBind(b *testing.B) {
	i := bindInstance(b)
	for _, name := range []string{"word", "tagged", "child"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := i.Bind(name); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// Bind before starting the workers so adjacent handles exercise adjacent
// stack allocations. Each worker owns a separate instance.
func BenchmarkBoundMapParallel(b *testing.B) {
	p := ixgotest.Compile(b, mapChunkSum, nil)
	workers := make(chan *x.Func, runtime.GOMAXPROCS(0))
	for range cap(workers) {
		workers <- ixgotest.Func(b, p, "sum")
	}
	arg := mapChunkInput(1)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		f := <-workers
		for pb.Next() {
			f.Budget = 8
			if _, err := f.Call(arg); err != x.ErrBudget {
				b.Error(err)
				return
			}
			f.Budget = x.DefaultBudget
			if v, err := f.Resume(); err != nil || v.Int() != 4 {
				b.Error(v, err)
				return
			}
		}
	})
}
