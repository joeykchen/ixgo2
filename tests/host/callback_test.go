package host_test

import (
	"errors"
	"reflect"
	"runtime"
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

func TestCancelUnwindsParkedHosts(t *testing.T) {
	var f *x.Func
	var order []int
	var reenter error
	var failure string
	calls := 0
	visit := func(cb func()) {
		calls++
		n := calls
		defer func() {
			order = append(order, n)
			if n == 2 {
				_, reenter = f.Resume()
				switch failure {
				case "host":
					panic("cleanup")
				case "hostGoexit":
					runtime.Goexit()
				}
			}
		}()
		cb()
	}
	b := x.Bindings{"pause": x.Yield{}, "visit": visit}
	p := ixgotest.Compile(t, `func visit(func())
		func inner(){ visit(func(){ pause() }) }
		func run(){ visit(inner) }`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		for _, where := range []string{"host", "hook", "goexit", "hostGoexit"} {
			failure, calls, order, reenter = where, 0, nil, nil
			i := ixgotest.New(t, prog)
			f = ixgotest.Bind(t, i, "run")
			var leaves []string
			i.SetFuncHookFor([]string{"run", "inner"}, nil, func(d x.DebugInfo) {
				leaves = append(leaves, d.Function)
				if d.Function == "inner" {
					switch where {
					case "hook":
						panic("cleanup")
					case "goexit":
						runtime.Goexit()
					}
				}
			})
			if _, err := f.Call(); err != x.ErrYield {
				t.Fatal(err)
			}
			if where == "goexit" || where == "hostGoexit" {
				done := make(chan struct{})
				go func() {
					defer close(done)
					f.Cancel()
					t.Error("cancel swallowed Goexit")
				}()
				<-done
			} else if v := catchPanic(func() { f.Cancel() }); v != "cleanup" {
				t.Fatalf("%s: unexpected panic %v", where, v)
			}
			if !slices.Equal(leaves, []string{"inner", "run"}) || !slices.Equal(order, []int{2, 1}) || reenter != x.ErrBusy {
				t.Fatalf("%s: leaves %v, cleanup order %v, reentry %v", where, leaves, order, reenter)
			}
			if _, err := f.Resume(); err != x.ErrIdle {
				t.Fatalf("resumed canceled frame: %v", err)
			}
			i.SetFuncHook(nil, nil)
			if _, err := f.Call(); err != x.ErrYield {
				t.Fatal(err)
			}
			if err := f.Cancel(); err != nil || !slices.Equal(order, []int{2, 1, 4, 3}) {
				t.Fatalf("second cancel: %v, order %v", err, order)
			}
		}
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
	const src = `
		func visit(func(),func(int) int,func(),func())
		func run()int{
			n:=1
			visit(nil,func(k int)int{n=n*k+1;return n},func(){n-=2},nil)
			return n
		}
	`
	visit := func(first func(), mul func(int) int, dec, last func()) {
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
	}
	static := x.HostFunc[func(func(), func(int) int, func(), func())](func(f x.CallFrame) {
		mul := f.Callback(1)
		visit(f.Action(0), func(n int) int { return mul(x.Int(n))[0].Int() }, f.Action(2), f.Action(3))
	})
	check := func(host any) {
		keep = nil
		p := ixgotest.Compile(t, src, x.Bindings{"visit": host})
		if got := ixgotest.Run(t, p, "run").Int(); got != 41 || keep(0) != 1 {
			t.Fatal(got)
		}
	}
	check(static)
	if nativeMethods {
		check(visit)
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

// A synchronous event raised from one callback can invoke another one
// registered by the very same host. Neither host may be replayed on resume.
func TestNestedCallbackEvent(t *testing.T) {
	var fire func()
	var order []int
	b := x.Bindings{
		"pause": x.Yield{},
		"bus": func(start, event func()) {
			defer func() { order = append(order, 2) }()
			fire = event
			start()
		},
		"fire": func() {
			defer func() { order = append(order, 1) }()
			fire()
		},
	}
	p := ixgotest.Compile(t, `import "iter"
		var N int
		func bus(start, event func())
		func fire()
		func worker() {
			done := make(chan bool)
			go func() { fire(); done <- true }()
			<-done
		}
		func producer() {
			next, stop := iter.Pull(func(yield func(int)bool){ fire(); yield(7) })
			next()
			stop()
		}
		func run(path string, hold bool) int {
			bus(func(){
				N=1
				switch path {
				case "worker": worker()
				case "iterator": producer()
				default: fire()
				}
				N=N*10+3
			},func(){ N=N*10+2; if hold {pause()} })
			return N
		}
		func fail()(n int){
			defer func(){n=recover().(int)}()
			bus(func(){fire()}, func(){panic(42)})
			return
		}
	`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		f := ixgotest.Bind(t, i, "run")
		advance := func(v x.Value, err error) (x.Value, error) {
			for step := 0; step < 500 && err == x.ErrBudget; step++ {
				v, err = f.Resume()
			}
			return v, err
		}
		for _, path := range []string{"direct", "worker", "iterator"} {
			for _, budget := range []int{1, x.DefaultBudget} {
				f.Budget = budget
				for _, action := range []string{"return", "resume", "cancel"} {
					order = nil
					v, err := advance(f.Call(x.String(path), x.Bool(action != "return")))
					if action != "return" {
						n, _ := i.Global("N")
						if err != x.ErrYield || n.Int() != 12 || len(order) != 0 {
							t.Fatalf("%s paused: %v, N=%v, order=%v", path, err, n, order)
						}
						if action == "cancel" {
							err = f.Cancel()
						} else {
							v, err = advance(f.Resume())
						}
					}
					if err != nil || action != "cancel" && v.Int() != 123 || !slices.Equal(order, []int{1, 2}) {
						t.Fatalf("%s %s: %v, %v, order=%v", path, action, err, v, order)
					}
				}
			}
		}
		if v := ixgotest.Invoke(t, i, "fail"); v.Int() != 42 {
			t.Fatal(v)
		}
	}
}

// A dormant producer can move its parked host to another call and task.
func TestCallbackParkedProducer(t *testing.T) {
	var fire func()
	closed := false
	p := ixgotest.Compile(t, `import "iter"
		func bus(start, event func())
		func fire()
		var next,stop = iter.Pull(func(yield func(int)bool){
			bus(func(){ yield(1); fire(); yield(3) },func(){pause()})
		})
		func take() int {v,_:=next();return v}
		func worker() int {c:=make(chan int);go func(){c<-take()}();return <-c}
		func halt() {stop()}
	`, x.Bindings{
		"pause": x.Yield{},
		"bus":   func(start, event func()) { fire = event; start(); closed = true },
		"fire":  func() { fire() },
	})
	i := ixgotest.New(t, p)
	if v := ixgotest.Invoke(t, i, "take"); v.Int() != 1 || closed {
		t.Fatal(v, closed)
	}
	f := ixgotest.Bind(t, i, "worker")
	if _, err := f.Call(); err != x.ErrYield || closed {
		t.Fatal(err, closed)
	}
	if v, err := f.Resume(); err != nil || v.Int() != 3 || closed {
		t.Fatal(v, err, closed)
	}
	ixgotest.Invoke(t, i, "halt")
	if !closed || catchPanic(fire) != x.ErrYield {
		t.Fatal("saved callback did not run independently")
	}
}

// The child owns its suspension even if the host returns before Resume.
func TestNestedCallbackHandle(t *testing.T) {
	tr := x.NewExecutionTracker(func(x.ExecutionPosition) {}, x.ExecutionOptions{TrackStack: true})
	defer tr.Close()
	var fire func()
	var child *x.Func
	var ids []uint64
	var childErr error
	b := x.Bindings{
		"pause": x.Yield{},
		"bus": func(event func()) {
			fire = event
			ids = append(ids, tr.CurrentID())
			_, childErr = child.Call()
			ids = append(ids, tr.CurrentID())
		},
		"fire": func() { fire() },
	}
	p, err := (compiler.Options{ExecutionTracker: tr}).CompileFiles(map[string]string{"event.go": `package main
		var N int
		func bus(event func())
		func fire()
		func nested() { defer func(){N=N+100}(); fire(); N=N+10 }
		func run() int {bus(func(){N=1;pause();N=N+1});return N}
	`}, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, cancel := range []bool{false, true} {
		i := ixgotest.New(t, p)
		child = ixgotest.Bind(t, i, "nested")
		ids = nil
		v, err := ixgotest.Bind(t, i, "run").Call()
		if err != nil || v.Int() != 1 || childErr != x.ErrYield || len(ids) != 2 || ids[0] == 0 || ids[0] != ids[1] || tr.CurrentID() != 0 {
			t.Fatalf("outer %v %v, child %v, IDs %v", v, err, childErr, ids)
		}
		want := 112
		if cancel {
			err = child.Cancel()
			want = 1
		} else {
			_, err = child.Resume()
		}
		if n, _ := i.Global("N"); err != nil || n.Int() != want || tr.CurrentID() != 0 {
			t.Fatal(err, n)
		}
	}
}

func TestNestedCallbackReturn(t *testing.T) {
	var event func(int) int
	b := x.Bindings{
		"bus":  func(start func(), fn func(int) int) { event = fn; start() },
		"fire": func(n int) int { return event(n) + event(n+1) },
	}
	p := ixgotest.Compile(t, `
		func bus(func(),func(int)int)
		func fire(int)int
		func recurse(n int)int{if n<=1{return n};return recurse(n-1)+1}
		func run()int{
			n:=0
			bus(func(){n=fire(20)},func(k int)int{return recurse(k)})
			return n
		}
	`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if v := ixgotest.Run(t, prog, "run"); v.Int() != 41 || event(11) != 11 {
			t.Fatal(v)
		}
	}
}

// A scalar child can call a host which fires a callback owned by its caller.
// The child must keep that host parked until its own Resume or Cancel.
func TestScalarCallbackHandle(t *testing.T) {
	t.Run("linked", func(t *testing.T) { testScalarCallbackHandle(t, false) })
	t.Run("bound", func(t *testing.T) { testScalarCallbackHandle(t, true) })
}

func testScalarCallbackHandle(t *testing.T, dynamic bool) {
	var event func(int) int
	var child *x.Func
	var suspended error
	var calls, closed int
	bus := func(cb func(int) int) {
		event = cb
		if suspended == nil {
			_, suspended = child.Call(x.Int(40))
		}
		for steps := 0; steps < 100 && suspended == x.ErrBudget; steps++ {
			_, suspended = child.Resume()
		}
	}
	b := x.Bindings{
		"pause": x.Yield{},
		"fire": func(n int) int {
			calls++
			defer func() { closed++ }()
			return event(n) + 1
		},
	}
	outer := `func outer(bus func(func(int)int)){bus(handler)}`
	if !dynamic {
		b["bus"] = bus
		outer = `func outer(){bus(handler)}`
	}
	p := ixgotest.Compile(t, `
		func fire(int)int
		func inner(n int)int{if n<0{return n+1};return fire(n)}
		func handler(n int)int{pause();return n+1}
	`+outer, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		child = ixgotest.Bind(t, i, "inner")
		var args []x.Value
		if dynamic {
			fn, err := i.BindCallback(bus)
			if err != nil {
				t.Fatal(err)
			}
			args = []x.Value{fn}
		}
		for _, tc := range []struct {
			budget int
			resume bool
		}{{1, false}, {x.DefaultBudget, false}, {x.DefaultBudget, true}} {
			for _, cancel := range []bool{true, false} {
				calls, closed, suspended = 0, 0, nil
				if tc.resume {
					// Suspend before the first host call. Only Resume
					// runs inside the outer callback.
					child.Budget = 1
					_, suspended = child.Call(x.Int(40))
					if suspended != x.ErrBudget || calls != 0 {
						t.Fatalf("before reentry: child=%v calls=%d", suspended, calls)
					}
				}
				child.Budget = tc.budget
				ixgotest.Invoke(t, i, "outer", args...)
				if suspended != x.ErrYield || calls != 1 || closed != 0 {
					t.Fatalf("child=%v calls=%d closed=%d", suspended, calls, closed)
				}
				child.Budget = x.DefaultBudget
				if cancel {
					if err := child.Cancel(); err != nil {
						t.Fatal(err)
					}
				} else if v, err := child.Resume(); err != nil || v.Int() != 42 {
					t.Fatal(v, err)
				}
				if calls != 1 || closed != 1 {
					t.Fatal(calls, closed)
				}
				// The same handle is reusable after either exit.
				if v := ixgotest.Call(t, child, x.Int(-3)); v.Int() != -2 {
					t.Fatal(v)
				}
			}
		}
	}
}
