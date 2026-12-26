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
 func(c *Cell) first() int { return first(c.v) }
 func(c *Cell) at(n int) int { return at(c.v,n) }
 func read() int { step();return c.first()+c.at(1) }
 func ordinary() any {return c.v}
 func share() { promote(&c.v) }
 func replace(v any) { c.v=v }
`

func pointBindings(watch func(x.CallFrame)) x.Bindings {
	return x.Bindings{
		"watch":      x.HostFunc[func(any)](watch),
		"first":      x.ValueGetter(func(v point) int { return v[0] }, x.CallFrame.SetInt),
		"at":         x.ValueQuery(func(v point, n int) int { return v[n] }),
		"promote":    x.HostFunc[func(any)](func(f x.CallFrame) { x.ValuePointer(f, 0, func(a any) point { return a.(point) }, nil) }),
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
		// Reentry materializes the pending value. The enclosing update must
		// invalidate that snapshot even when it started with an unboxed mirror.
		read := ixgotest.Bind(t, i, "ordinary")
		stop := ixgotest.Bind(t, i, "stop")
		var old any
		if _, err := stop.Call(x.Any(func() {
			v, err := read.Call()
			if err != nil {
				panic(err)
			}
			old = v.Interface()
		})); err != nil || old != after {
			t.Fatal(err, old, after)
		}
		after[1]++
		if v, err := read.Call(); err != nil || v.Interface() != after {
			t.Fatal(err, v, after)
		}

		if _, err := stop.Call(x.Any(nil)); err != nil {
			t.Fatal(err)
		}
		after[1]++
		calls := 0
		if _, err := stop.Call(x.Any(func() { calls++; i.Abort() })); err != nil {
			t.Fatal(err)
		}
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

// Relink ordinary functions and a frame getter against typed adapters. The
// reverse direction must also preserve the original native call signatures.
func TestValueMethodRelink(t *testing.T) {
	var live *point
	watch := func(f x.CallFrame) { live = x.WatchValue[point](f, 0) }
	typed, plain := pointBindings(watch), pointBindings(watch)
	plain["first"] = x.HostFunc[func(any) int](func(f x.CallFrame) { f.SetInt(0, f.Any(0).(point)[0]) })
	plain["at"] = func(v any, i int) int { return v.(point)[i] }
	plain["horizontal"] = func(v any, n int) any { p := v.(point); p[0] += n; return p }
	old := ixgotest.Compile(t, pointScript, plain)
	newCode := ixgotest.Rebind(t, old, typed)
	for _, p := range []*x.Program{newCode, ixgotest.Rebind(t, newCode, plain)} {
		i := ixgotest.New(t, p)
		ixgotest.Invoke(t, i, "setup", x.Any(point{7, 4}))
		run := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "read")).(func() int)
		n := testing.AllocsPerRun(50, func() {
			if run() != live[0]+live[1] {
				t.Fatal(*live)
			}
		})
		if p == newCode && n != 0 {
			t.Fatal("typed reads allocated", n)
		}
		ixgotest.Invoke(t, i, "replace", x.Any("foreign"))
		if _, err := i.CallOnce("read"); err == nil {
			t.Fatal("accepted a different dynamic type")
		}
		ixgotest.Invoke(t, i, "replace", x.Any(point{10, 20}))
		stop := ixgotest.Bind(t, i, "stop")
		if _, err := stop.Call(x.Any(nil)); err != nil {
			t.Fatal(err)
		}
		promote := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "share")).(func())
		calls := 0
		if _, err := stop.Call(x.Any(func() { calls++; promote() })); err != nil || calls != 1 || *live != (point{10, 22}) {
			t.Fatal(err, calls, live)
		}
	}
}

// Loading a new adapter into an old image must preserve the original write,
// even when reentry changes the target and the result to store is nil.
func TestValueUpdatePromotion(t *testing.T) {
	const src = `
 type Cell struct{ v any }
 var c *Cell
 func(c *Cell) move(n int) { c.v = move(c.v,n) }
 func setup(v any) { c=&Cell{v}; watch(&c.v) }
 func share() { promote(&c.v) }
 func run() { c.move(1) }
 func read() any { return c.v }
 `
	var live *any
	var share func()
	var calls int
	op := func(v any, n int) any {
		calls++
		if share == nil {
			return v
		}
		share()
		return nil
	}
	h := x.Bindings{
		"watch":   x.HostFunc[func(any)](func(f x.CallFrame) { live = x.WatchValue[any](f, 0) }),
		"promote": x.HostFunc[func(any)](func(f x.CallFrame) { x.ValuePointer(f, 0, func(v any) any { return v }, nil) }),
		"move":    op,
	}
	old := ixgotest.Compile(t, src, h)
	h["move"] = x.ValueUpdate(op)
	i := ixgotest.New(t, ixgotest.Rebind(t, old, h))
	ixgotest.Invoke(t, i, "setup", x.Any(42))
	run := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "run")).(func())
	run()
	share = ixgotest.GoFunc(t, ixgotest.Bind(t, i, "share")).(func())
	run()
	if v := ixgotest.Invoke(t, i, "read").Interface(); v != nil || *live != nil || calls != 2 {
		t.Fatalf("read %v, mirror %v, calls %d", v, *live, calls)
	}
}
