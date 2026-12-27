package runtime_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type mapPoll struct {
	context.Context
	calls   int
	onSlice func()
}

func (c *mapPoll) Err() error {
	c.calls++
	if c.calls == 2 {
		c.onSlice()
	}
	return c.Context.Err()
}

const mapChunkSum = `func sum(m map[int]int) int {
	n:=0; for _,v:=range m { n+=v }; return n
}`

func suspendMapRange(t testing.TB, f *x.Func, arg x.Value, budget int) {
	f.Budget = budget
	if _, err := f.Call(arg); err != x.ErrBudget {
		t.Helper()
		t.Fatalf("expected map suspension, got %v", err)
	}
	f.Budget = x.DefaultBudget
}

// A suspended script map must retain its own iterator and observe deletions
// made before the next step, even if another instance finishes a range.
func TestScriptMapCursorResume(t *testing.T) {
	h := x.Bindings{"pause": x.Yield{}}
	p := ixgotest.Compile(t, `
var m = map[int][]int{1:{1}, 2:{1}, 3:{1}}
func sum() int {
	n := 0
	for _, v := range m { n += v[0]; pause() }
	return n
}
func drain() { for k := range m { delete(m, k) } }
`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i := ixgotest.New(t, q)
		f := ixgotest.Bind(t, i, "sum")
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		ixgotest.Run(t, q, "drain")
		ixgotest.Invoke(t, i, "drain")
		if v, err := f.Resume(); err != nil || v.Int() != 1 {
			t.Fatal(v, err)
		}
	}
}

func TestScriptMapCursorFault(t *testing.T) {
	p := ixgotest.Compile(t, `func run() {
	for _, v := range map[int][]int{1:nil} {
		_ = v[0]
	}
}`, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, q, "run")
		want := callPanic(t, f)
		f.Budget = 1
		_, err := f.Call()
		for err == x.ErrBudget {
			_, err = f.Resume()
		}
		got, ok := errors.AsType[*x.PanicError](err)
		if !ok || got.Position.Line != 4 || got.Position != want.Position || got.Message() != want.Message() {
			t.Fatalf("single-step fault %v, full fault %v", err, want)
		}
	}
}

// The second read fails independently of range order. Both the complete
// range and a live cursor must charge the failing instruction exactly once.
func TestScriptMapReadFault(t *testing.T) {
	p := ixgotest.Compile(t, `var rows = map[int][]int{1:{7}, 2:{7}, 3:{7}}
func read() int {
	s, i := 0, 0
	for _, row := range rows {
		s += row[i]
		i++
	}
	return s
}`, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, q)
		f := ixgotest.Bind(t, i, "read")
		var stats x.ExecutionStats
		i.SetExecutionStats(&stats)
		want := callPanic(t, f)
		units := stats.Units
		if want.Position.Line != 6 || units == 0 {
			t.Fatal(want, units)
		}
		for budget := 1; budget <= int(units)+1; budget++ {
			stats = x.ExecutionStats{}
			f.Budget = budget
			_, err := f.Call()
			for err == x.ErrBudget {
				_, err = f.Resume()
			}
			got, ok := errors.AsType[*x.PanicError](err)
			if !ok || got.Position != want.Position || got.Message() != want.Message() || stats.Units != units {
				t.Fatalf("budget %d: got %v after %d, want %v after %d", budget, err, stats.Units, want, units)
			}
		}
	}
}

func TestScriptMapChunkContext(t *testing.T) {
	p := ixgotest.Compile(t, `
var m = make(map[uint16][]int)
func fill() { for k:=0; k<1024; k++ { m[uint16(k)] = []int{k+1} } }
func drain() { clear(m) }
func sum() int {
	s:=0; for k,v:=range m { s+=v[0]-int(k) }; return s
}`, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, q)
		f := ixgotest.Bind(t, i, "sum")
		drain := func() { ixgotest.Invoke(t, i, "drain") }
		ixgotest.Invoke(t, i, "fill")
		i.SetDebug(func(x.DebugInfo) {})
		f.Budget = 1024
		if _, err := f.Call(); err != x.ErrBudget {
			t.Fatal(err)
		}
		drain()
		want, err := f.Resume()
		if err != nil || want.Int() <= 0 || want.Int() >= 1024 {
			t.Fatal(want, err)
		}
		i.SetDebug(nil)
		f.Budget = x.DefaultBudget
		ixgotest.Invoke(t, i, "fill")
		ctx := &mapPoll{Context: context.Background(), onSlice: drain}
		if got, err := f.CallContext(ctx); err != nil || got.Int() != want.Int() {
			t.Fatalf("got %v, %v, want %d rows before clear", got, err, want.Int())
		}
	}
}

func TestMapChunkContext(t *testing.T) {
	for _, tc := range []struct {
		body  string
		value func(int) int
	}{
		{"for _,v:=range m { n+=v }", func(int) int { return 1 }},
		{"for k,v:=range m { n+=v-k }", func(k int) int { return k + 1 }},
		{"for range m { n++ }", func(int) int { return 0 }},
	} {
		t.Run(tc.body, func(t *testing.T) {
			p := ixgotest.Compile(t, "func sum(m map[int]int)int{n:=0;"+tc.body+"; return n}", nil)
			checkMapChunkContext(t, p, tc.value)
		})
	}
}

func checkMapChunkContext(t *testing.T, p *x.Program, value func(int) int) {
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, q, "sum")
		m := make(map[int]int, 1024)
		arg := x.MapValue(m)
		fill := func() {
			for n := range 1024 {
				m[n] = value(n)
			}
		}
		fill()
		suspendMapRange(t, f, arg, 1024)
		clear(m)
		want, err := f.Resume()
		if err != nil || want.Int() <= 0 || want.Int() >= 1024 {
			t.Fatal(want, err)
		}
		fill()
		ctx := &mapPoll{Context: context.Background(), onSlice: func() { clear(m) }}
		if got, err := f.CallContext(ctx, arg); err != nil || got.Int() != want.Int() {
			t.Fatalf("got %v, %v, want %d", got, err, want.Int())
		}
		fill()
		parent, cancel := context.WithCancel(context.Background())
		ctx = &mapPoll{Context: parent, onSlice: cancel}
		_, err = f.CallContext(ctx, arg)
		cancel()
		if err != context.Canceled || len(f.Stack()) != 0 {
			t.Fatal(err, f.Stack())
		}
		if got := ixgotest.Call(t, f, arg); got.Int() != 1024 {
			t.Fatal(got)
		}
	}
}

func TestMapCountStride(t *testing.T) {
	p := ixgotest.Compile(t, `func sum(m map[int]int, n, step int) int {
		for range m { n += step }; return n
	}`, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, q, "sum")
		for _, step := range []int{-7, 0, 1, int(^uint(0) >> 1)} {
			for _, budget := range []int{1, 8, 13, 17, x.DefaultBudget} {
				f.Budget = budget
				v, err := f.Call(mapChunkInput(1), x.Int(3), x.Int(step))
				for err == x.ErrBudget {
					v, err = f.Resume()
				}
				if err != nil || v.Int() != 3+4*step {
					t.Fatalf("step %d budget %d: got %v, %v", step, budget, v, err)
				}
			}
		}
	}
}

// Enabling the debugger between slices must restore per-instruction events.
func TestMapChunkObserveResume(t *testing.T) {
	p := ixgotest.Compile(t, `
	func count(m map[int]bool) int { n:=0; for range m { n++ }; return n }
	`, nil)
	m := make(map[int]bool, 64)
	for j := range 64 {
		m[j] = true
	}
	trace := func(observeStart bool) []uintptr {
		i := ixgotest.New(t, p)
		var pcs []uintptr
		record := func(d x.DebugInfo) { pcs = append(pcs, d.PC) }
		if observeStart {
			i.SetDebug(record)
		}
		f := ixgotest.Bind(t, i, "count")
		suspendMapRange(t, f, x.MapValue(m), 50)
		pcs = nil
		i.SetDebug(record)
		if v, err := f.Resume(); err != nil || v.Int() != len(m) {
			t.Fatal(v, err)
		}
		return pcs
	}
	if want, got := trace(true), trace(false); len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("resume trace changed with observer: got %v, want %v", got, want)
	}
}

func mapChunkInput(n int) x.Value {
	return x.MapValue(map[int]int{1: n, 2: n, 3: n, 4: n})
}

// Hold more live cursors than fit in the persistent slots, then resume and reuse
// them on independent instances under contention.
func TestMapChunkConcurrent(t *testing.T) {
	p := ixgotest.Compile(t, mapChunkSum, nil)
	var handles [16]*x.Func
	for j := range handles {
		handles[j] = ixgotest.Func(t, p, "sum")
		suspendMapRange(t, handles[j], mapChunkInput(j+1), 8)
	}
	runtime.GC()
	for j, f := range handles {
		t.Run("range", func(t *testing.T) {
			t.Parallel()
			n := j + 1
			arg := mapChunkInput(n)
			for run := range 32 {
				if run != 0 {
					suspendMapRange(t, f, arg, 8)
				}
				if v, err := f.Resume(); err != nil || v.Int() != 4*n {
					t.Fatalf("range %d returned %v, %v", n, v, err)
				}
			}
		})
	}
}

// All handles must hold distinct cursors until resumed, including those
// that previously used the overflow pool.
func mapChunkWave(t testing.TB, p *x.Program, width int) func() {
	handles := make([]*x.Func, width)
	for j := range handles {
		handles[j] = ixgotest.Func(t, p, "sum")
	}
	arg := mapChunkInput(1)
	return func() {
		for _, f := range handles {
			suspendMapRange(t, f, arg, 8)
		}
		for _, f := range handles {
			if v, err := f.Resume(); err != nil || v.Int() != 4 {
				t.Fatal(v, err)
			}
		}
	}
}

func TestMapChunkOverlap(t *testing.T) {
	p := ixgotest.Compile(t, mapChunkSum, nil)
	run := mapChunkWave(t, p, 32)
	run()
	run()
	runtime.GC()
	runtime.GC()
	run()
}

func BenchmarkMapChunkOverlap(b *testing.B) {
	p := ixgotest.Compile(b, mapChunkSum, nil)
	for _, width := range []int{1, 8, 16, 64} {
		b.Run(strconv.Itoa(width), func(b *testing.B) {
			run := mapChunkWave(b, p, width)
			run()
			b.ReportAllocs()
			for b.Loop() {
				run()
			}
		})
	}
}
