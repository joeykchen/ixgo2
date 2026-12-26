package host_test

import (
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
