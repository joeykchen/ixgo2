package workload

import "testing"

// Loader compiles, initializes and binds one Frame before measurement.
// Both interpreters keep the same instance across warmup and timed calls.
type Loader func(testing.TB, string) func(int) float64

func CheckFrames(t *testing.T, load Loader) {
	t.Helper()
	numeric, host := load(t, Numeric), load(t, Host)
	for _, n := range []int{0, 1, 74, 75, 512, N} {
		if got, want := numeric(n), WantNumeric(n); got != want {
			t.Fatalf("Numeric(%d) = %v, want %v", n, got, want)
		}
		if got, want := host(n), WantHost(n); got != want {
			t.Fatalf("Host(%d) = %v, want %v", n, got, want)
		}
	}
	for _, tc := range Composites {
		frame := load(t, tc.Source)
		for _, n := range []int{0, 1, N, N, 3} {
			if got, want := frame(n), float64(n*n); got != want {
				t.Fatalf("%s(%d) = %v, want %v", tc.Name, n, got, want)
			}
		}
	}
	// Exercise persistent state and rebounds even when benchmarks are skipped.
	tick, ref := load(t, Tick), NewMotion()
	for step := range 512 {
		if got := tick(1); !ref.Check(got) {
			t.Fatalf("Tick at step %d = %v, position (%v, %v), want (%v, %v)", step+1, got, LastX, LastY, ref.X, ref.Y)
		}
	}
}

func BenchmarkComposite(b *testing.B, load Loader) {
	for _, tc := range Composites {
		b.Run(tc.Name, func(b *testing.B) {
			benchmarkFrame(b, load(b, tc.Source), N*N)
		})
	}
}

func BenchmarkNumeric(b *testing.B, load Loader) {
	benchmarkFrame(b, load(b, Numeric), WantNumeric(N))
}

func BenchmarkHost(b *testing.B, load Loader) {
	benchmarkFrame(b, load(b, Host), WantHost(N))
}

func benchmarkFrame(b *testing.B, frame func(int) float64, want float64) {
	if got := frame(N); got != want {
		b.Fatalf("warmup = %v, want %v", got, want)
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := frame(N); got != want {
			b.Fatalf("Frame = %v, want %v", got, want)
		}
	}
}

func BenchmarkTick(b *testing.B, load Loader) {
	frame, ref := load(b, Tick), NewMotion()
	if got := frame(1); !ref.Check(got) {
		b.Fatalf("warmup: %v", got)
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := frame(1); !ref.Check(got) {
			b.Fatalf("Tick: %v", got)
		}
	}
}

// BenchmarkStart includes creating a fresh program and instance, running init,
// binding Frame, checking its first result and releasing the handle.
func BenchmarkStart(b *testing.B, start func(int) float64) {
	want := WantNumeric(1)
	b.ReportAllocs()
	for b.Loop() {
		if got := start(1); got != want {
			b.Fatalf("first Frame(1) = %v, want %v", got, want)
		}
	}
}
