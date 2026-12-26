package runtime_test

import (
	"context"
	"slices"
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

func TestMapChunkContext(t *testing.T) {
	p := ixgotest.Compile(t, `
 func sum(m map[int]int) int { s:=0;for _,v:= range m { s+=v };return s }
 `, nil)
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
		f.Budget = 1024
		if _, err := f.Call(arg); err != x.ErrBudget {
			t.Fatal(err)
		}
		clear(m)
		f.Budget = x.DefaultBudget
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
		f.Budget = 50
		if _, err := f.Call(x.MapValue(m)); err != x.ErrBudget {
			t.Fatal(err)
		}
		pcs = nil
		i.SetDebug(record)
		f.Budget = x.DefaultBudget
		if v, err := f.Resume(); err != nil || v.Int() != len(m) {
			t.Fatal(v, err)
		}
		return pcs
	}
	if want, got := trace(true), trace(false); len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("resume trace changed with observer: got %v, want %v", got, want)
	}
}
