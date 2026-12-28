package host_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func newHostInstance(t *testing.T, p *x.Program, host any) *x.Instance {
	t.Helper()
	i, err := p.NewWithConfig(x.InstanceConfig{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestInstanceHost(t *testing.T) {
	const src = `
var start = read()
func value() int { return start+read() }
func plain(n int) int { return add(n,1) }
`
	h := x.Bindings{
		"read": x.HostFuncWithContext[func() int](func(host any, f x.CallFrame) {
			if host == nil {
				f.SetInt(0, -1)
				return
			}
			f.SetInt(0, *host.(*int))
		}),
		"add": func(a, b int) int { return a + b },
	}
	p := ixgotest.Compile(t, src, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !slices.ContainsFunc(q.ExplainPlan(), func(plan x.FunctionPlan) bool { return plan.Name == "plain" && plan.Frame == "word" }) {
			t.Fatal("context adapter changed ordinary scalar calls")
		}
		if got := ixgotest.Run(t, q, "value").Int(); got != -2 {
			t.Fatal(got)
		}
		a, b := 20, 40
		left := newHostInstance(t, q, &a)
		right, err := q.Instantiate(x.InstanceConfig{Host: &b})
		if err != nil {
			t.Fatal(err)
		}
		b++
		if err = right.RunInit(); err != nil {
			t.Fatal(err)
		}
		a, b = 22, 9
		if got := ixgotest.Invoke(t, right, "value").Int(); got != 50 {
			t.Fatal(got)
		}
		f := ixgotest.Bind(t, left, "value")
		if got := testing.AllocsPerRun(50, func() {
			if v, err := f.Call(); err != nil || v.Int() != 42 {
				t.Fatal(v, err)
			}
		}); got != 0 {
			t.Errorf("%v allocations", got)
		}
	}
}

func TestInstanceHostBudgets(t *testing.T) {
	type state struct{ calls int }
	h := x.Bindings{
		"visit": x.HostFuncWithContext[func(int)](func(host any, frame x.CallFrame) {
			host.(*state).calls += frame.Int(0)
		}),
		"pair": x.HostFuncWithContext[func(int, int) (int, int)](func(host any, f x.CallFrame) {
			host.(*state).calls++
			if site := f.Site(); site.ArgBase != 0 || site.Second != 1 || site.ResBase != 3 || site.ResCount != 2 {
				t.Fatalf("unexpected host registers: %+v", site)
			}
			f.SetInt(0, f.Int(1))
			if f.Int(0) > 0 {
				f.SetInt(1, f.Int(0))
			}
		}),
	}
	p := ixgotest.Compile(t, `func run() int {
		visit(1)
		a,b:=pair(40,1)
		c,d:=pair(0,1)
		visit(2)
		return a+b+c+d
	}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		var s state
		i := newHostInstance(t, q, &s)
		f := ixgotest.Bind(t, i, "run")
		defer f.Release()
		type stop struct {
			calls int
			units uint64
			stack []x.DebugInfo
		}
		run := func(budget int) stop {
			var stats x.ExecutionStats
			i.SetExecutionStats(&stats)
			s.calls = 0
			f.Budget = budget
			v, err := f.Call()
			at := stop{s.calls, stats.Units, f.Stack()}
			if err == x.ErrBudget {
				f.Budget = x.DefaultBudget
				v, err = f.Resume()
			}
			if err != nil || v.Int() != 42 || s.calls != 5 {
				t.Fatal(budget, v, err, s.calls)
			}
			return at
		}
		n := int(run(x.DefaultBudget).units)
		for budget := 1; budget <= n; budget++ {
			i.SetFuncHook(func(x.DebugInfo) {}, nil)
			want := run(budget)
			i.SetFuncHook(nil, nil)
			got := run(budget)
			if got.calls != want.calls || got.units != want.units || !slices.Equal(got.stack, want.stack) {
				t.Fatalf("budget %d: got %+v, want %+v", budget, got, want)
			}
		}
	}
}

func TestInstanceHostFault(t *testing.T) {
	h := x.Bindings{"visit": x.HostFuncWithContext[func(int)](func(_ any, frame x.CallFrame) {
		if frame.Int(0) != 0 {
			panic("stop")
		}
	})}
	p := ixgotest.Compile(t, `func run(n int){visit(0);visit(n)}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i := ixgotest.New(t, q)
		i.SetUnhandledPanic(func(x.PanicError) {})
		f := ixgotest.Bind(t, i, "run")
		var want []x.DebugInfo
		for _, trace := range []bool{false, true} {
			if trace {
				i.SetFuncHook(func(x.DebugInfo) {}, nil)
			}
			_, err := f.Call(x.Int(1))
			var fault *x.PanicError
			if !errors.As(err, &fault) || fault.Value != "stop" {
				t.Fatal(err)
			}
			frames := slices.Collect(fault.Frames())
			if len(frames) != 2 || frames[1].Function != "run" {
				t.Fatal(frames)
			}
			if !trace {
				want = frames
			} else if !slices.Equal(frames, want) {
				t.Fatalf("traced frames %v, unobserved frames %v", frames, want)
			}
			f.PropagateHostPanics = true
			if v := catchPanic(func() { f.Call(x.Int(1)) }); v != "stop" {
				t.Fatal(v)
			}
			f.PropagateHostPanics = false
			if _, err := f.Call(x.Int(0)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestInstanceHostVariadic(t *testing.T) {
	h := x.Bindings{"sum": x.HostFuncWithContext[func(int, ...int) int](func(_ any, f x.CallFrame) {
		if site := f.Site(); !site.Variadic || site.ArgCount != 2 || site.Second != 1 || site.ResBase != 3 || site.ResCount != 1 {
			t.Fatalf("unexpected variadic layout: %+v", site)
		}
		tail := x.HostSlice[int](f, 1)
		arg := f.Int(0)
		n := arg
		if n == 1 && tail != nil {
			t.Fatal("empty variadic argument must be nil")
		}
		for _, v := range tail {
			n += v
		}
		f.SetInt(0, n)
		if f.Int(0) != arg {
			t.Fatal("result overwrote the argument")
		}
	})}
	p := ixgotest.Compile(t, `var xs=[]int{20,10}
		func run()int { return sum(1)+sum(2,3,4)+sum(2,xs...) }`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i := ixgotest.New(t, q)
		f := ixgotest.Bind(t, i, "run")
		for j := range 3 {
			if j == 2 {
				i.SetFuncHook(func(x.DebugInfo) {}, nil)
			}
			if got := ixgotest.Call(t, f); got.Int() != 42 {
				t.Fatal(got)
			}
		}
	}
}

func TestInstanceHostFrameLimit(t *testing.T) {
	calls := 0
	h := x.Bindings{"visit": x.HostFuncWithContext[func()](func(any, x.CallFrame) { calls++ })}
	p := ixgotest.Compile(t, "func run(){visit()}", h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i, err := q.NewWithConfig(x.InstanceConfig{MaxCallFrames: 1})
		if err != nil {
			t.Fatal(err)
		}
		f := ixgotest.Bind(t, i, "run")
		f.PropagateHostPanics = true
		_, err = f.Call()
		fault, ok := errors.AsType[*x.PanicError](err)
		if !ok || fault.Value != "script stack limit exceeded" || calls != 0 {
			t.Fatalf("limit reached after %d host calls: %v", calls, err)
		}
	}
}

func TestInstanceHostReentry(t *testing.T) {
	type state struct {
		value int
		saved x.HostCallback
	}
	h := x.Bindings{
		"read": x.HostFuncWithContext[func() int](func(host any, f x.CallFrame) { f.SetInt(0, host.(*state).value) }),
		"visit": x.HostFuncWithContext[func(func() int) int](func(host any, f x.CallFrame) {
			s := host.(*state)
			s.saved = f.Callback(0)
			f.SetInt(0, s.saved()[0].Int()+s.value)
		}),
		"pause": x.Yield{},
	}
	p := ixgotest.Compile(t, `
func run()int{return visit(func()int{return read()})}
func later()int{pause();return read()}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		a, b := &state{value: 21}, &state{value: 5}
		left := newHostInstance(t, q, a)
		if got := ixgotest.Invoke(t, left, "run").Int(); got != 42 {
			t.Fatal(got)
		}
		first := ixgotest.Bind(t, left, "later")
		if _, err := first.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, newHostInstance(t, q, b), "run").Int(); got != 10 {
			t.Fatal(got)
		}
		a.value = 42
		if a.saved()[0].Int() != 42 || b.saved()[0].Int() != 5 {
			t.Fatal("retained callback crossed instances")
		}
		if v, err := first.Resume(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestInstanceHostSuspend(t *testing.T) {
	type state struct {
		wait  chan struct{}
		calls int
	}
	spec := x.HostFuncWithContext[func(int) int](func(host any, f x.CallFrame) {
		s := host.(*state)
		s.calls++
		f.Suspend(s.wait, func(f x.CallFrame) { f.SetInt(0, s.calls+f.Int(0)) })
	})
	spec.Async = true
	h := x.Bindings{"read": spec}
	p := ixgotest.Compile(t, `func run()int{return read(41)}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		s := &state{wait: make(chan struct{})}
		f := ixgotest.Bind(t, newHostInstance(t, q, s), "run")
		if _, err := f.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		close(s.wait)
		if v, err := f.Resume(); err != nil || v.Int() != 42 || s.calls != 1 {
			t.Fatal(v, err, s.calls)
		}
	}
}

func TestInstanceHostRelink(t *testing.T) {
	const src = "func run()int{return read()}"
	for _, async := range []bool{false, true} {
		spec := x.HostFuncWithContext[func() int](func(any, x.CallFrame) { panic("original adapter") })
		spec.Async = async
		h := x.Bindings{"read": spec}
		data, err := x.MarshalEntryPoints(ixgotest.Compile(t, src, h), "run")
		if err != nil {
			t.Fatal(err)
		}
		spec.InvokeWithContext = func(host any, f x.CallFrame) { f.SetInt(0, host.(int)) }
		h["read"] = spec
		p, m, err := (x.PublicationHost{Bindings: h, Entries: []string{"run"}}).Inspect(data)
		if err != nil {
			t.Fatal(err)
		}
		mode := "context"
		if async {
			mode = "async-context"
		}
		if len(m.Imports) != 1 || m.Imports[0].Mode != mode {
			t.Fatal(m.Imports)
		}
		if got := ixgotest.Invoke(t, newHostInstance(t, p, 42), "run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

func TestCallFrameInstanceAcrossReentry(t *testing.T) {
	var active *x.Instance
	check := func(f x.CallFrame) {
		if f.Instance() != active {
			t.Fatalf("frame from instance %p, want %p", f.Instance(), active)
		}
	}
	h := x.Bindings{
		"enter": x.HostFunc[func(func() int) int](func(f x.CallFrame) {
			check(f)
			f.SetInt(0, f.Callback(0)()[0].Int())
			check(f)
		}),
		"read": x.HostFunc[func() int](func(f x.CallFrame) {
			check(f)
			f.SetInt(0, 21)
		}),
	}
	p := ixgotest.Compile(t, "func Run() int {return read()+enter(func() int {return read()})}", h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		active = ixgotest.New(t, q)
		for _, trace := range []bool{false, true} {
			if trace {
				active.SetFuncHook(func(x.DebugInfo) {}, nil)
			}
			if got := ixgotest.Invoke(t, active, "Run").Int(); got != 42 {
				t.Fatalf("got %d", got)
			}
		}
	}
}
