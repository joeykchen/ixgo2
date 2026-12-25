package runtime_test

import (
	"context"
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func asyncPrograms(t *testing.T, src string, b x.Bindings) []*x.Program {
	t.Helper()
	p := ixgotest.Compile(t, src, b)
	return []*x.Program{p, ixgotest.Rebind(t, p, b)}
}

func TestHostAsync(t *testing.T) {
	const src = `
	func fetch(int,string)([]byte,error)
	func run(n int)int{
		load:=fetch
		buf,err:=load(n,"id")
		if err!=nil{return -1}
		return int(buf[0])
	}`
	var wait chan struct{}
	starts, finishes := 0, 0
	h := x.Bindings{"fetch": x.HostAsync[func(int, string) ([]byte, error)](func(f x.CallFrame) {
		starts++
		f.Suspend(wait, func(f x.CallFrame) {
			finishes++
			if f.String(1) != "id" {
				panic("lost argument")
			}
			if f.Int(0) < 0 {
				f.SetError(1, errors.New("bad"))
				return
			}
			x.SetHostSlice(f, 0, []byte{byte(f.Int(0))})
		})
	})}
	for _, prog := range asyncPrograms(t, src, h) {
		fn := ixgotest.Func(t, prog, "run")
		for _, budget := range []int{1, 2, 7, x.DefaultBudget} {
			fn.Budget = budget
			advance := func(v x.Value, e error) (x.Value, error) {
				for n := 0; n < 200 && e == x.ErrBudget; n++ {
					v, e = fn.Resume()
				}
				return v, e
			}
			for _, n := range []int{42, -1} {
				wait = make(chan struct{}, 1)
				starts, finishes = 0, 0
				if _, e := advance(fn.Call(x.Int(n))); e != x.ErrWouldBlock {
					t.Fatal(e)
				}
				if _, e := advance(fn.Resume()); e != x.ErrWouldBlock || starts != 1 || finishes != 0 {
					t.Fatal(e, starts, finishes)
				}
				wait <- struct{}{}
				if v, e := advance(fn.Resume()); e != nil || v.Int() != n || starts != 1 || finishes != 1 {
					t.Fatal(v, e, starts, finishes)
				}
			}
		}
	}
}

func TestAsyncReentry(t *testing.T) {
	const src = `func run()int{
			n:=0
			result:=visit(func(x int)int{n+=x;return n})
			return n+result
	}`
	var first, second chan struct{}
	h := x.Bindings{"visit": x.HostAsync[func(func(int) int) int](func(f x.CallFrame) {
		cb := f.Callback(0)
		cb(x.Int(1))
		f.Suspend(first, func(f x.CallFrame) {
			cb(x.Int(10))
			f.Suspend(second, func(f x.CallFrame) { f.SetInt(0, cb(x.Int(10))[0].Int()) })
		})
	})}
	for _, prog := range asyncPrograms(t, src, h) {
		first, second = make(chan struct{}), make(chan struct{})
		fn := ixgotest.Func(t, prog, "run")
		if _, e := fn.Call(); e != x.ErrWouldBlock {
			t.Fatal(e)
		}
		close(first)
		if _, e := fn.Resume(); e != x.ErrWouldBlock {
			t.Fatal(e)
		}
		close(second)
		if v, e := fn.Resume(); e != nil || v.Int() != 42 {
			t.Fatal(v, e)
		}
	}
}

func TestAsyncCancel(t *testing.T) {
	var wait chan struct{}
	finishes := 0
	b := x.Bindings{"fetch": x.HostAsync[func() int](func(f x.CallFrame) {
		f.Suspend(wait, func(f x.CallFrame) { finishes++; f.SetInt(0, 42) })
	})}
	for _, program := range asyncPrograms(t, `func run()int{return fetch()}`, b) {
		fn := ixgotest.Func(t, program, "run")
		finishes = 0
		for _, cancel := range []bool{false, true} {
			wait = make(chan struct{})
			if _, err := fn.Call(); err != x.ErrWouldBlock {
				t.Fatal(err)
			}
			if cancel {
				ctx, stop := context.WithCancel(context.Background())
				stop()
				if _, err := fn.ResumeContext(ctx); err != context.Canceled {
					t.Fatal(err)
				}
			} else if err := fn.Cancel(); err != nil {
				t.Fatal(err)
			}
			close(wait)
			if finishes != 0 {
				t.Fatal("completion after cancellation")
			}
		}
		if v, err := fn.CallContext(context.Background()); err != nil || v.Int() != 42 || finishes != 1 {
			t.Fatal(v, err, finishes)
		}
	}
}

func BenchmarkAsyncReady(b *testing.B) {
	done := make(chan struct{})
	close(done)
	p := ixgotest.Compile(b, `func run()int{return fetch()}`, x.Bindings{"fetch": x.HostAsync[func() int](func(f x.CallFrame) {
		f.Suspend(done, func(f x.CallFrame) { f.SetInt(0, 42) })
	})})
	fn := ixgotest.Func(b, p, "run")
	b.ReportAllocs()
	for b.Loop() {
		if v, err := fn.Call(); err != nil || v.Int() != 42 {
			b.Fatal(v, err)
		}
	}
}

func TestAsyncNilCallback(t *testing.T) {
	wait := make(chan struct{})
	close(wait)
	h := x.Bindings{
		"visit": x.HostAsync[func(int, func()) (int, int)](func(f x.CallFrame) {
			if f.Callback(1) != nil {
				panic("non-nil visitor")
			}
			f.SetInt(0, f.Int(0))
			f.Suspend(wait, func(f x.CallFrame) {
				if f.Callback(1) != nil {
					panic("non-nil continuation visitor")
				}
				f.SetInt(1, 2)
			})
		}),
		"check": func(cb func() int) int {
			if cb != nil {
				panic("non-nil callback")
			}
			return 40
		},
	}
	for _, prog := range asyncPrograms(t, `func run()int{a,b:=visit(check(nil),nil);return a+b}`, h) {
		if v := ixgotest.Run(t, prog, "run"); v.Int() != 42 {
			t.Fatal(v)
		}
	}
}

func TestAsyncRetainedCallback(t *testing.T) {
	var saved x.HostCallback
	var gate chan struct{}
	b := x.Bindings{"watch": x.HostAsync[func(func() int) int](func(f x.CallFrame) {
		saved = f.Callback(0)
		f.Suspend(gate, func(f x.CallFrame) { f.SetInt(0, saved()[0].Int()) })
	})}
	for _, prog := range asyncPrograms(t, `func run()int{n:=0;return watch(func()int{n++;return n})}`, b) {
		f := ixgotest.Func(t, prog, "run")
		gate = make(chan struct{})
		if _, err := f.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if v := saved()[0].Int(); v != 1 {
			t.Fatal(v)
		}
		close(gate)
		if v, err := f.Resume(); err != nil || v.Int() != 2 {
			t.Fatal(v, err)
		}
		if v := saved()[0].Int(); v != 3 {
			t.Fatal(v)
		}
	}
}

func TestAsyncFailures(t *testing.T) {
	ready := make(chan struct{})
	close(ready)
	for name, host := range map[string]x.HostSpec{
		"synchronous": x.HostFunc[func()](func(f x.CallFrame) { f.Suspend(ready, nil) }),
		"duplicate":   x.HostAsync[func()](func(f x.CallFrame) { f.Suspend(ready, nil); f.Suspend(ready, nil) }),
		"finish":      x.HostAsync[func()](func(f x.CallFrame) { f.Suspend(ready, func(x.CallFrame) { panic("failed") }) }),
	} {
		t.Run(name, func(t *testing.T) {
			b := x.Bindings{"work": host}
			for _, prog := range asyncPrograms(t, `func run()(ok bool){defer func(){ok=recover()!=nil}();work();return false}`, b) {
				if !ixgotest.Run(t, prog, "run").Bool() {
					t.Fatal("missing panic")
				}
			}
		})
	}
}

func TestAsyncImageMode(t *testing.T) {
	type sig = func(func())
	sync, async := x.HostFunc[sig](func(x.CallFrame) {}), x.HostAsync[sig](func(x.CallFrame) {})
	for _, pair := range [][2]x.HostSpec{{sync, async}, {async, sync}} {
		b := x.Bindings{"work": pair[0]}
		data := ixgotest.Marshal(t, ixgotest.Compile(t, `func run(){work(nil)}`, b))
		b["work"] = pair[1]
		if _, err := (x.LoadOptions{}).LoadBytecode(data, b); err == nil {
			t.Fatal("rebound incompatible continuation layout")
		}
	}
}

func BenchmarkNilHostCallback(b *testing.B) {
	for name, bind := range map[string]any{
		"static": x.HostFunc[func(func() int) int](func(f x.CallFrame) {
			if f.Callback(0) != nil {
				panic("non-nil")
			}
			f.SetInt(0, 42)
		}),
		"native": func(cb func() int) int {
			if cb != nil {
				panic("non-nil")
			}
			return 42
		},
	} {
		b.Run(name, func(b *testing.B) {
			p := ixgotest.Compile(b, "func run()int{return test(nil)}", x.Bindings{"test": bind})
			f := ixgotest.Func(b, p, "run")
			b.ReportAllocs()
			for b.Loop() {
				if v, e := f.Call(); e != nil || v.Int() != 42 {
					b.Fatal(v, e)
				}
			}
		})
	}
}

func BenchmarkAsyncSignalReceive(b *testing.B) {
	done := make(chan struct{})
	close(done)
	p := ixgotest.Compile(b, `func run()int{return fetch()}`, x.Bindings{"fetch": x.HostAsync[func() int](func(f x.CallFrame) {
		f.Suspend(done, func(f x.CallFrame) { f.SetInt(0, 42) })
	})})
	fn := ixgotest.Func(b, p, "run")
	b.ReportAllocs()
	for b.Loop() {
		if v, err := fn.Call(); err != nil || v.Int() != 42 {
			b.Fatal(v, err)
		}
	}
}
