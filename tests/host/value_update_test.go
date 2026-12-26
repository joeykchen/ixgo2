package host_test

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A point requires boxing when passed through any.
type point [2]int

const pointScript = `
 type Cell struct{ v any }
 func(c *Cell) move(n int){ c.v = horizontal(c.v, n) }
 func(c *Cell) shift(fn any){ c.v = vertical(c.v, fn) }
 var c *Cell
 func setup(v any) { c=&Cell{v}; watch(&c.v) }
 func step() { c.move(1); c.shift(nil) }
 func snapshot() (any,any) { old:=*c; step(); return old.v,c.v }
 func stop(fn any) { c.shift(fn) }
`

func pointBindings(watch func(x.CallFrame)) x.Bindings {
	return x.Bindings{
		"watch":      x.HostFunc[func(any)](watch),
		"horizontal": x.ValueUpdate(func(v point, n int) point { v[0] += n; return v }),
		"vertical": x.ValueUpdate(func(v point, fn any) point {
			v[1]++
			if fn != nil {
				fn.(func())()
			}
			return v
		}),
	}
}

func TestValueUpdate(t *testing.T) {
	var mirror *point
	var log valueLog
	host := pointBindings(func(f x.CallFrame) {
		if log != nil {
			f.WatchAny(0, &log)
			return
		}
		mirror = x.WatchValue[point](f, 0)
	})
	p := ixgotest.Compile(t, pointScript, host)
	for _, code := range []*x.Program{p, ixgotest.Rebind(t, p, host)} {
		i := ixgotest.New(t, code)
		start := x.Any(point{1, 2})
		step := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "step")).(func())
		log = valueLog{}
		ixgotest.Invoke(t, i, "setup", start)
		step()
		if !slices.Equal([]any(log), []any{point{1, 2}, point{2, 2}, point{2, 3}}) {
			t.Fatal(log)
		}

		log, mirror = nil, nil
		ixgotest.Invoke(t, i, "setup", start)
		if mirror == nil {
			t.Fatal("typed watch unavailable")
		}
		if n := testing.AllocsPerRun(50, step); n != 0 {
			t.Errorf("step allocated %g objects", n)
		}
		before := *mirror
		v := ixgotest.Invoke(t, i, "snapshot").Results()
		after := point{before[0] + 1, before[1] + 1}
		if v[0].Interface() != before || v[1].Interface() != after || *mirror != after {
			t.Fatal("copy or update lost", v, mirror)
		}
		calls := 0
		ixgotest.Invoke(t, i, "stop", x.Any(func() { calls++; i.Abort() }))
		if calls != 1 || *mirror != after {
			t.Fatal("abort", calls, mirror)
		}
	}
}

func BenchmarkValueUpdate(b *testing.B) {
	host := pointBindings(func(f x.CallFrame) { x.WatchValue[point](f, 0) })
	i := ixgotest.New(b, ixgotest.Compile(b, pointScript, host))
	ixgotest.Invoke(b, i, "setup", x.Any(point{}))
	step := ixgotest.GoFunc(b, ixgotest.Bind(b, i, "step")).(func())
	b.ReportAllocs()
	for b.Loop() {
		step()
	}
}
