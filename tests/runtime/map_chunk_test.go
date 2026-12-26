package runtime_test

import (
	"context"
	"runtime"
	"slices"
	"sync"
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

func suspendMapRange(t *testing.T, f *x.Func, arg x.Value, budget int) {
	t.Helper()
	f.Budget = budget
	if _, err := f.Call(arg); err != x.ErrBudget {
		t.Fatal(err)
	}
	f.Budget = x.DefaultBudget
}

func TestMapChunkContext(t *testing.T) {
	p := ixgotest.Compile(t, mapChunkSum, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, q, "sum")
		m := make(map[int]int, 1024)
		arg := x.MapValue(m)
		fill := func() {
			for n := range 1024 {
				m[n] = 1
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

// Suspended loops must retain distinct, live cursors until they finish.
func TestMapChunkInterleave(t *testing.T) {
	p := ixgotest.Compile(t, mapChunkSum, nil)
	first, second := ixgotest.Func(t, p, "sum"), ixgotest.Func(t, p, "sum")
	suspendMapRange(t, first, x.MapValue(map[int]int{1: 1, 2: 1, 3: 1, 4: 1}), 8)
	suspendMapRange(t, second, x.MapValue(map[int]int{1: 3, 2: 3, 3: 3, 4: 3}), 8)
	runtime.GC()
	if v, err := second.Resume(); err != nil || v.Int() != 12 {
		t.Fatal(v, err)
	}
	if v, err := first.Resume(); err != nil || v.Int() != 4 {
		t.Fatal(v, err)
	}
}

// Use more independent handles than there are idle cursor slots.
func TestMapChunkConcurrent(t *testing.T) {
	p := ixgotest.Compile(t, mapChunkSum, nil)
	var workers sync.WaitGroup
	for n := 1; n <= 16; n++ {
		f := ixgotest.Func(t, p, "sum")
		arg := x.MapValue(map[int]int{1: n, 2: n, 3: n, 4: n})
		workers.Go(func() {
			for range 32 {
				f.Budget = 8
				if _, err := f.Call(arg); err != x.ErrBudget {
					t.Errorf("range %d failed to suspend: %v", n, err)
					return
				}
				f.Budget = x.DefaultBudget
				if v, err := f.Resume(); err != nil || v.Int() != 4*n {
					t.Errorf("range %d returned %v, %v", n, v, err)
					return
				}
			}
		})
	}
	workers.Wait()
}
