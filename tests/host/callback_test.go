package host_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostReentry(t *testing.T) {
	var kept func(int) int
	var events []int
	p := ixgotest.Compile(t, `
    var n int
    func visit(fn func())
    func save(fn func(int)int)
    func run()int {
        visit(func(){for range 20 {n++}})
        save(func(k int)int{n+=k;return n})
        return n
    }
    `, x.Bindings{
		"visit": func(cb func()) { events = append(events, 1); cb(); cb(); events = append(events, 2) },
		"save":  func(cb func(int) int) { kept = cb; events = append(events, cb(2)) },
	})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 1
	v, err := f.Call()
	steps := 0
	for errors.Is(err, x.ErrBudget) && steps < 2000 {
		if len(events) == 1 && steps == 10 {
			n, _ := i.Global("n")
			if n.Int() >= 20 {
				t.Fatal("callback escaped the step budget")
			}
		}
		steps++
		v, err = f.Resume()
	}
	if err != nil || steps < 40 || v.Int() != 42 || len(events) != 3 || events[2] != 42 || kept(2) != 44 {
		t.Fatalf("result=%v err=%v steps=%d events=%v", v, err, steps, events)
	}
}

func TestHostCallbackPanicAndCancellation(t *testing.T) {
	closed := 0
	recovered := 0
	p := ixgotest.Compile(t, `
        func visit(fn func())
        func hold(){visit(func(){pause()})}
        func bad(){visit(func(){panic(9)})}
        func nilArg(){visit(nil)}
        func nested(){visit(func(){visit(func(){pause()})})}
        func caught()(v int){defer func(){v=recover().(int)}();visit(func(){panic(11)});return}
    `, x.Bindings{"pause": x.Yield{}, "visit": func(cb func()) {
		defer func() { closed++ }()
		if cb == nil {
			return
		}
		defer func() {
			if p := recover(); p != nil {
				if p != 9 {
					panic(p)
				}
				recovered++
			}
		}()
		cb()
	}})
	i := ixgotest.New(t, p)
	for _, name := range []string{"hold", "nested"} {
		f := ixgotest.Bind(t, i, name)
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
	if closed != 3 {
		t.Fatal("parked hosts", closed)
	}
	ixgotest.Invoke(t, i, "bad")
	ixgotest.Invoke(t, i, "nilArg")
	if recovered != 1 || closed != 5 {
		t.Fatalf("closed=%d recovered=%d", closed, recovered)
	}
	caught := ixgotest.Bind(t, i, "caught")
	if got := ixgotest.Call(t, caught).Int(); got != 11 {
		t.Fatal(got)
	}
	if got := ixgotest.GoFunc(t, caught).(func() int)(); got != 11 {
		t.Fatal(got)
	}
}

func TestGoFuncCallbackPanic(t *testing.T) {
	// A host defer can recover a second callback panic while the first
	// is still unwinding, even when both are panic(nil).
	h := x.Bindings{"visit": func(cb, cleanup func()) {
		defer catchPanic(cleanup)
		cb()
	}}
	p := ixgotest.Compile(t, `
		func visit(func(), func())
		func boom(v any) { panic(v) }
		func cleanup() { panic(nil) }
		func fail(v any) { visit(func() { boom(v) }, cleanup) }
		func caught(v any) (out any) { defer func(){ out = recover() }(); fail(v); return }
	`, h)
	i := ixgotest.New(t, p)
	var events []string
	i.SetPanic(func(p *x.PanicInfo) { events = append(events, p.Function) })
	fail := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "fail")).(func(any))
	for _, v := range []any{nil, 11} {
		events = nil
		got := catchPanic(func() { fail(v) })
		if fault, ok := got.(*x.PanicError); !ok || fault.Value != v || fault.Function != "boom" {
			t.Errorf("panic(%v) escaped as %T: %v", v, got, got)
		}
		if !slices.Equal(events, []string{"boom", "cleanup"}) {
			t.Errorf("panic(%v) reported by %v", v, events)
		}
	}
	caught := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "caught")).(func(any) any)
	payload := []int{11}
	if got, ok := caught(payload).([]int); !ok || len(got) != 1 || &got[0] != &payload[0] {
		t.Fatalf("script recovered %v", got)
	}

	// A different slice with identical contents is a new host panic.
	replacement := slices.Clone(payload)
	h["visit"] = func(cb, _ func()) {
		defer func() { recover(); panic(replacement) }()
		cb()
	}
	q := ixgotest.Rebind(t, p, h)
	caught = ixgotest.GoFunc(t, ixgotest.Func(t, q, "caught")).(func(any) any)
	if got, ok := catchPanic(func() { caught(payload) }).([]int); !ok || len(got) != 1 || &got[0] != &replacement[0] {
		t.Fatalf("host recovered %v", got)
	}
}

func TestCallbackRejectsEmptyBox(t *testing.T) {
	p := ixgotest.Compile(t, `func get()[]any{return []any{func(){}}}
    func echo(v any)any{return v}`, nil)
	i := ixgotest.New(t, p)
	box := ixgotest.Invoke(t, i, "get").Anys()[0]
	typ := reflect.TypeOf(box)
	echo := ixgotest.Bind(t, i, "echo")
	for _, v := range []any{reflect.Zero(typ).Interface(), reflect.New(typ.Elem()).Interface()} {
		if _, err := i.BindCallback(v); err == nil {
			t.Fatal("accepted uninitialized callback")
		}
		if _, err := echo.Call(x.Any(v)); err == nil {
			t.Fatal("exposed uninitialized callback")
		}
	}
}

func TestCancelUnwindsPanickingHost(t *testing.T) {
	var f *x.Func
	var order []int
	var reenter error
	calls := 0
	visit := func(cb func()) {
		calls++
		n := calls
		defer func() {
			order = append(order, n)
			if n == 2 {
				_, reenter = f.Resume()
				panic("cleanup")
			}
		}()
		cb()
	}
	p := ixgotest.Compile(t, `func visit(func())
    func run(){visit(func(){visit(func(){pause()})})}`, x.Bindings{"pause": x.Yield{}, "visit": visit})
	f = ixgotest.Func(t, p, "run")
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	if v := catchPanic(func() { f.Cancel() }); v != "cleanup" {
		t.Fatalf("unexpected panic %v", v)
	}
	if !slices.Equal(order, []int{2, 1}) || reenter != x.ErrBusy {
		t.Fatalf("cleanup order %v, reentry %v", order, reenter)
	}
	if _, err := f.Resume(); err != x.ErrIdle {
		t.Fatalf("resumed canceled frame: %v", err)
	}
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil || !slices.Equal(order, []int{2, 1, 4, 3}) {
		t.Fatalf("second cancel: %v, order %v", err, order)
	}
}

func TestInitStopsParkedCallback(t *testing.T) {
	for _, tc := range []struct {
		body  string
		cause error
	}{
		{"pause()", x.ErrYield},
		{"select{}", x.ErrWouldBlock},
		{"for{}", x.ErrBudget},
	} {
		done := 0
		p := ixgotest.Compile(t, `func hold(func())
        func init(){hold(func(){`+tc.body+`})}`, x.Bindings{
			"pause": x.Yield{},
			"hold":  func(fn func()) { defer func() { done++ }(); fn() },
		})
		i, err := p.NewWithConfig(x.InstanceConfig{InitBudget: 100})
		if !errors.Is(err, tc.cause) || i != nil || done != 1 {
			t.Errorf("body %s: err=%v, cleanup=%d", tc.body, err, done)
		}
	}
}

func TestMultipleHostCallbacks(t *testing.T) {
	var left, right func()
	var calls, returned int
	p := ixgotest.Compile(t, `
		var n int
		func visit(a,b func())
		func run(k int) int {
			visit(func(){k++;n=k}, func(){k*=2;n=k})
			return n
		}
		func nils(){visit(nil,func(){n++});visit(func(){n++},nil);visit(nil,nil)}
	`, x.Bindings{"visit": func(a, b func()) {
		calls++
		if a != nil && b != nil {
			left, right = a, b
			for _, fn := range []func(){b, a, b, a} {
				fn()
				returned++
			}
		} else if a != nil {
			a()
		} else if b != nil {
			b()
		}
	}})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 1
	v, err := f.Call(x.Int(3))
	steps := 0
	for err == x.ErrBudget && steps < 200 {
		steps++
		before := returned
		v, err = f.Resume()
		if returned > before+1 {
			t.Fatal("callbacks escaped the shared step budget")
		}
	}
	if err != nil || v.Int() != 15 || calls != 1 || returned != 4 {
		t.Fatal(v, err, calls, returned)
	}
	right()
	left()
	ixgotest.Invoke(t, i, "nils")
	if n, _ := i.Global("n"); n.Int() != 33 || calls != 4 {
		t.Fatal(n, calls)
	}
	right()
	if n, _ := i.Global("n"); n.Int() != 62 {
		t.Fatal("detached closure", n)
	}
}

func TestMixedHostCallbacks(t *testing.T) {
	var keep func(int) int
	p := ixgotest.Compile(t, `
		func visit(func(),func(int) int,func(),func())
		func run()int{
			n:=1
			visit(nil,func(k int)int{n=n*k+1;return n},func(){n-=2},nil)
			return n
		}
	`, x.Bindings{"visit": func(first func(), mul func(int) int, dec, last func()) {
		if first != nil || last != nil {
			panic("typed nil callback")
		}
		if mul(3) != 4 {
			panic("first result")
		}
		dec()
		if mul(20) != 41 {
			panic("second result")
		}
		keep = mul
	}})
	if got := ixgotest.Run(t, p, "run").Int(); got != 41 || keep(0) != 1 {
		t.Fatal(got)
	}
}

func TestMultipleHostCallbacksUnwind(t *testing.T) {
	var closed, caught int
	var retained func()
	recoverFirst := func(fn func()) {
		if p := catchPanic(fn); p != 8 {
			t.Errorf("first callback panic: %v", p)
		}
		caught++
	}
	p := ixgotest.Compile(t, `
		var visits int
		func visit(func(),func())
		func first(){visits++;panic(8)}
		func hold(){visit(first,func(){pause()})}
		func fail()(n int){defer func(){n=recover().(int)}();visit(first,func(){panic(11)});return}
	`, x.Bindings{"pause": x.Yield{}, "visit": func(a, b func()) {
		defer func() { closed++ }()
		retained = a
		recoverFirst(a)
		b()
	}})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "hold")
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil || closed != 1 || caught != 1 {
		t.Fatal(err, closed, caught)
	}
	recoverFirst(retained)
	if got := ixgotest.Invoke(t, i, "fail").Int(); got != 11 || closed != 2 || caught != 3 {
		t.Fatal(got, closed, caught)
	}
	if n, _ := i.Global("visits"); n.Int() != 3 {
		t.Fatal(n)
	}
}

func TestMultipleHostCallbacksRejectMismatches(t *testing.T) {
	for _, host := range []any{
		(func(func(), func()))(nil),
		func(func(), func(int) int) {},
		func(func(), int) {},
		func(func(), func()) int { return 1 },
	} {
		if _, err := compiler.Compile("invalid.go", "package main;func visit(func(),func())", x.Bindings{"visit": host}); err == nil {
			t.Fatalf("accepted %T", host)
		}
	}
}

func TestHostFactory(t *testing.T) {
	var retained func() any
	var exited int
	h := x.Bindings{"callbacks.Fill": func(fn func() any, a []any) {
		defer func() { exited++ }()
		retained = fn
		for j := range a {
			a[j] = fn()
		}
	}}
	p := ixgotest.Compile(t, `import "callbacks"
    var visits int
    func run()int{
        n:=19
        a:=make([]any,2)
        callbacks.Fill(func()any{ for range 10 {visits++}; n++; return n },a)
        return a[0].(int)+a[1].(int)
    }`, h)
	code := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(code, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		exited = 0
		i := ixgotest.New(t, prog)
		f := ixgotest.Bind(t, i, "run")
		f.Budget = 1
		_, err := f.Call()
		for step := 0; step < 100 && err == x.ErrBudget; step++ {
			if n, _ := i.Global("visits"); n.Int() == 1 {
				break
			}
			_, err = f.Resume()
		}
		if n, _ := i.Global("visits"); err != x.ErrBudget || exited != 0 || n.Int() != 1 {
			t.Fatal(err, exited, n)
		}
		if err = f.Cancel(); err != nil || exited != 1 {
			t.Fatal(err, exited)
		}
		f.Budget = 1000
		if got := ixgotest.Call(t, f).Int(); got != 41 || retained() != 22 {
			t.Fatal(got)
		}
	}
}

func TestHostMixedFactories(t *testing.T) {
	p := ixgotest.Compile(t, `
        func check(func(),func()any)
        func run() {
            check(func(){},nil)
            check(nil,func()any{return "ready"})
        }`, x.Bindings{"check": func(action func(), factory func() any) {
		if (action == nil) == (factory == nil) || factory != nil && factory() != "ready" {
			panic("bad factory")
		}
	}})
	ixgotest.Run(t, p, "run")
}

func TestCancelHookFailure(t *testing.T) {
	var stopped []int
	calls := 0
	b := x.Bindings{
		"pause": x.Yield{},
		"visit": func(cb func()) {
			calls++
			id := calls
			defer func() { stopped = append(stopped, id) }()
			cb()
		},
	}
	p := ixgotest.Compile(t, `func visit(func())
 func run(){visit(func(){visit(func(){pause()})})}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		calls, stopped = 0, nil
		i := ixgotest.New(t, prog)
		i.SetFuncHookFor([]string{"run"}, nil, func(x.DebugInfo) { panic("leave") })
		f := ixgotest.Bind(t, i, "run")
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if got := catchPanic(func() { f.Cancel() }); got != "leave" {
			t.Fatalf("hook panic %v", got)
		}
		if !slices.Equal(stopped, []int{2, 1}) {
			t.Errorf("callback cleanup %v", stopped)
		}
		if _, err := f.Resume(); err != x.ErrIdle {
			t.Errorf("canceled frame resumed: %v", err)
		}
		i.SetFuncHook(nil, nil)
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatalf("reused handle: %v", err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
}
