//go:build !race

package runtime_test

import (
	"context"
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Keep binding and argument preparation outside the measured call.
func measuredIntCall(t testing.TB, ctx context.Context, f *x.Func, want int, args ...x.Value) func() {
	return func() {
		v, err := f.CallContext(ctx, args...)
		if err != nil || v.Int() != want {
			t.Fatalf("got %v, %v, want %d", v, err, want)
		}
	}
}

func TestPullAllocationDoesNotGrowWithYields(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
 func sum(n int) int {
  next,stop:=iter.Pull(func(yield func(int)bool){
   for j:=range n { if !yield(j) {return} }
  })
  defer stop()
  total:=0
  for {v,ok:=next();if !ok{return total};total+=v}
 }`, nil)
	f := ixgotest.Func(t, p, "sum")
	allocs := func(n int) float64 {
		return testing.AllocsPerRun(10, measuredIntCall(t, nil, f, n*(n-1)/2, x.Int(n)))
	}
	if one, many := allocs(1), allocs(1000); many > one {
		t.Fatalf("allocations: one yield %g, 1000 yields %g", one, many)
	}
}

// A final panic observer requires the VM to remember unwound frames,
// even when the caller eventually recovers. Reuse those records and
// the argument to the deferred call on successive invocations.
func recoveredPanicCall(t testing.TB) func() {
	p := ixgotest.Compile(t, `
	var total int
	func catch(n int) { if recover() != nil { total += n } }
	func fail() { panic(1) }
	func once(n int) { defer catch(n); fail() }
	func run() int { total = 0; once(40); once(2); return total }
	`, nil)
	i := ixgotest.New(t, p)
	i.SetUnhandledPanic(func(err x.PanicError) { t.Fatal(err) })
	return measuredIntCall(t, nil, ixgotest.Bind(t, i, "run"), 42)
}

func TestRecoveredPanicAllocation(t *testing.T) {
	if got := testing.AllocsPerRun(50, recoveredPanicCall(t)); got != 0 {
		t.Fatalf("recovered panics allocated %g objects per call", got)
	}
}

func BenchmarkRecoveredPanic(b *testing.B) {
	benchmarkWarmCall(b, recoveredPanicCall(b))
}

func BenchmarkDeferChain(b *testing.B) {
	p := ixgotest.Compile(b, `
	var n int
	func inc() { n++ }
	func chain() { for j:=0; j<64; j++ { defer inc() } }
	func run() int { n = 0; chain(); return n }
	`, nil)
	benchmarkWarmCall(b, measuredIntCall(b, nil, ixgotest.Func(b, p, "run"), 64))
}

func benchmarkWarmCall(b *testing.B, run func()) {
	run()
	b.ReportAllocs()
	for b.Loop() {
		run()
	}
}

func measuredMapCall(t testing.TB, ctx context.Context, n int) func() {
	p := ixgotest.Compile(t, `
func sum(m map[int]int) int {
	total := 0
	for k,v := range m { total += k+v }
	return total
}`, nil)
	f := ixgotest.Func(t, p, "sum")
	return measuredIntCall(t, ctx, f, n*n, mapRangeInput(n))
}

func mapRangeInput(n int) x.Value {
	m := make(map[int]int, n)
	for i := range n {
		m[i] = i + 1
	}
	return x.MapValue(m)
}

func TestBackgroundMapRange(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("Wasm keeps short scheduling slices")
	}
	for _, ctx := range []context.Context{context.Background(), context.TODO()} {
		if got := testing.AllocsPerRun(10, measuredMapCall(t, ctx, 1024)); got != 0 {
			t.Fatalf("map range with %v allocated %g objects per call", ctx, got)
		}
	}
}

func TestScriptMapRangeAllocation(t *testing.T) {
	p := ixgotest.Compile(t, `
var entries = map[int][]int{1: {20}, 2: {19}}
var empty map[string][]int
func sum() int {
	n := 0
	for k, v := range entries { n += k + v[0] }
	for range empty { n++ }
	return n
}`, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		run := measuredIntCall(t, nil, ixgotest.Func(t, q, "sum"), 42)
		if got := testing.AllocsPerRun(20, run); got != 0 {
			t.Fatalf("script map range allocated %g objects per call", got)
		}
	}
}

func TestCancelableMapRangeAllocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Compare the same context with and without a scheduling boundary.
	allocs := func(n int) float64 {
		return testing.AllocsPerRun(10, measuredMapCall(t, ctx, n))
	}
	if small, large := allocs(32), allocs(1024); large > small {
		t.Fatalf("map range allocated %g objects across slices, want at most %g", large, small)
	}
}

// The warmup runs on a separate instance and forces two GCs before measurement.
func TestMapChunkAllocationAcrossInstances(t *testing.T) {
	p := ixgotest.Compile(t, mapChunkSum, nil)
	f, next := ixgotest.Func(t, p, "sum"), ixgotest.Func(t, p, "sum")
	arg := mapChunkInput(1)
	got := testing.AllocsPerRun(1, func() {
		suspendMapRange(t, f, arg, 8)
		if v, err := f.Resume(); err != nil || v.Int() != 4 {
			t.Fatal(v, err)
		}
		if f != next {
			f = next
			runtime.GC()
			runtime.GC()
		}
	})
	if got != 0 {
		t.Fatalf("switching instances allocated %g objects per range", got)
	}
}

func BenchmarkBackgroundMapRange(b *testing.B) {
	benchmarkWarmCall(b, measuredMapCall(b, context.Background(), 1024))
}

func BenchmarkCancelableMapRange(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	benchmarkWarmCall(b, measuredMapCall(b, ctx, 1024))
}

func BenchmarkScriptMapCount(b *testing.B) {
	p := ixgotest.Compile(b, `
	var m = make(map[int][]int, 1024)
	func init() { for j := range 1024 { m[j] = nil } }
	func count() int { n := 0; for range m { n++ }; return n }
	`, nil)
	benchmarkWarmCall(b, measuredIntCall(b, nil, ixgotest.Func(b, p, "count"), 1024))
}

func BenchmarkCancelableMapCount(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := ixgotest.Compile(b, `func count(m map[int]int) int { n:=0; for range m {n++}; return n }`, nil)
	f := ixgotest.Func(b, p, "count")
	const n = 1024
	benchmarkWarmCall(b, measuredIntCall(b, ctx, f, n, mapRangeInput(n)))
}

func savedStep(t testing.TB) func() {
	var step func()
	p := ixgotest.Compile(t, `
	var Count int
	func save(func())
	func step() { Count++ }
	func install() { save(step) }
	`, x.Bindings{"save": func(fn func()) { step = fn }})
	ixgotest.Run(t, p, "install")
	return step
}

func TestRetainedStepAllocation(t *testing.T) {
	if got := testing.AllocsPerRun(50, savedStep(t)); got != 0 {
		t.Fatalf("retained step allocated %g objects per call", got)
	}
}

func BenchmarkRetainedStep(b *testing.B) {
	step := savedStep(b)
	b.ReportAllocs()
	for b.Loop() {
		step()
	}
}

func savedUnary(t testing.TB) func() {
	var next func(int) int
	p := ixgotest.Compile(t, `
	func save(func(int) int)
	func install() { save(func(n int) int { return n+1 }) }
	`, x.Bindings{"save": func(fn func(int) int) { next = fn }})
	ixgotest.Run(t, p, "install")
	return func() {
		if got := next(41); got != 42 {
			t.Fatalf("retained callback returned %d", got)
		}
	}
}

func TestRetainedUnaryAllocation(t *testing.T) {
	if got := testing.AllocsPerRun(50, savedUnary(t)); got != 0 {
		t.Fatalf("retained unary callback allocated %g objects per call", got)
	}
}

func BenchmarkRetainedUnary(b *testing.B) {
	call := savedUnary(b)
	b.ReportAllocs()
	for b.Loop() {
		call()
	}
}

// The captured condition needs tagged slots. The step uses a word stack.
func savedConditionStep(t testing.TB, typed bool) (func(), func()) {
	var cond func() bool
	var step func()
	p := ixgotest.Compile(t, `
	var Count int
	func save(func() bool, func())
	func install() {
		ready := true
		save(func() bool { return ready }, func() { Count++ })
	}
	`, x.Bindings{"save": x.HostFunc[func(func() bool, func())](func(f x.CallFrame) {
		if typed {
			cond, step = f.Condition(0), f.Action(1)
		} else {
			ready, next := f.Callback(0), f.Callback(1)
			cond = func() bool { return ready()[0].Bool() }
			step = func() { next() }
		}
	})})
	ixgotest.Run(t, p, "install")
	check := func() {
		if !cond() {
			t.Fatal("lost captured condition")
		}
	}
	return check, func() { check(); step() }
}

func TestRetainedConditionStepAllocation(t *testing.T) {
	check, pair := savedConditionStep(t, false)
	alone := testing.AllocsPerRun(50, check)
	if got := testing.AllocsPerRun(50, pair); got > alone {
		t.Fatalf("alternating callbacks allocated %g objects per pair, condition alone %g", got, alone)
	}
	_, typed := savedConditionStep(t, true)
	if got := testing.AllocsPerRun(50, typed); got != 0 {
		t.Fatalf("typed callbacks allocated %g objects per pair", got)
	}
}

func BenchmarkRetainedConditionStep(b *testing.B) {
	for _, name := range []string{"Frame", "Typed"} {
		b.Run(name, func(b *testing.B) {
			_, pair := savedConditionStep(b, name == "Typed")
			b.ReportAllocs()
			for b.Loop() {
				pair()
			}
		})
	}
}

func savedListeners(t testing.TB, typed bool) func() {
	var key func(int64)
	var message func(string, any)
	p := ixgotest.Compile(t, `
	var Count int64
	func install() {
		save(func(k int64) { Count += k }, func(name string, data any) {
			if name == "go" && data != nil { Count++ }
		})
	}
	`, x.Bindings{"save": x.HostFunc[func(func(int64), func(string, any))](func(f x.CallFrame) {
		if typed {
			key = x.HostListener(f, 0, x.Int64)
			message = x.HostListener2(f, 1, x.String, x.Any)
		} else {
			a, b := f.Callback(0), f.Callback(1)
			key = func(k int64) { a(x.Int64(k)) }
			message = func(name string, data any) { b(x.String(name), x.Any(data)) }
		}
	})})
	ixgotest.Run(t, p, "install")
	return func() { key(7); message("go", 42) }
}

func TestRetainedListenerAllocation(t *testing.T) {
	if n := testing.AllocsPerRun(50, savedListeners(t, true)); n != 0 {
		t.Fatalf("retained listeners allocated %g objects per pair", n)
	}
}

func BenchmarkRetainedListeners(b *testing.B) {
	for _, name := range []string{"Frame", "Typed"} {
		b.Run(name, func(b *testing.B) { benchmarkWarmCall(b, savedListeners(b, name == "Typed")) })
	}
}
