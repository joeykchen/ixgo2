package host_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestActionFactory(t *testing.T) {
	var made int
	var trace []int
	next := func() func() {
		made++
		id := made
		return func() { trace = append(trace, id) }
	}
	b := x.Bindings{"next": next, "none": func() func() { return nil }}
	p := ixgotest.Compile(t, `
		func run() bool {
			newAction := next
			a,b := newAction(),next()
			if a==nil || b==nil || none()!=nil { return false }
			defer a()
			a()
			b()
			return true
		}
		func use(factory func()func()) { f:=factory(); f(); f() }
	`, b)
	for _, code := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		made, trace = 0, nil
		ixgotest.CheckRun(t, code) // single-step, then normal execution
		if made != 4 || !slices.Equal(trace, []int{1, 2, 1, 3, 4, 3}) {
			t.Fatalf("created %d actions, calls %v", made, trace)
		}
		trace = nil
		i := ixgotest.New(t, code)
		v, err := i.BindCallback(next)
		if err != nil {
			t.Fatal(err)
		}
		ixgotest.Invoke(t, i, "use", v)
		if made != 5 || !slices.Equal(trace, []int{5, 5}) {
			t.Fatalf("bound factory created %d actions, calls %v", made, trace)
		}
	}
}

func TestBindNativeCallback(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Number int
 type Counter = int
 type Pred func(v Counter)bool
 type Recursive func(Recursive)
 func unused(Recursive){}
 func forward(p Pred)Pred{return p}
 func distinct(p func(Number)bool)bool{return p(1)}
 func sum(f func(...int)int, pair func(int)(int,int))int{
    a,b:=pair(4)
    return f(a,b)
 }
 func subtract(f func(int,int)int)int{return f(5,3)}
 func run(host func(func()int)int)int{
    n:=0
    return host(func()int{n++;return n})
 }
 `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		data := ixgotest.Marshal(t, prog)
		i := ixgotest.New(t, prog)
		bindGo := func(fn any) x.Value {
			t.Helper()
			v, err := i.BindCallback(fn)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		pred := bindGo(func(n int) bool { return n == 5 })
		forwarded := ixgotest.Invoke(t, i, "forward", pred).Func()
		if !ixgotest.Call(t, forwarded, x.Int(5)).Bool() {
			t.Fatal("lost callback")
		}
		for _, bad := range []any{(func(int) bool)(nil), func(string) string { return "" }, func(int) int { return 0 }} {
			if _, e := i.BindCallback(bad); e == nil {
				t.Fatalf("accepted %T", bad)
			}
		}
		for _, wrong := range []*x.Func{ixgotest.Bind(t, i, "distinct"), ixgotest.Func(t, prog, "forward")} {
			if _, e := wrong.Call(pred); e == nil {
				t.Fatal("accepted incompatible callback")
			}
		}
		host := bindGo(func(f func() int) int { return 10*f() + f() })
		if n := ixgotest.Invoke(t, i, "run", host).Int(); n != 12 {
			t.Fatal(n)
		}
		inner := bindGo(func() int { return 4 })
		if n := ixgotest.Call(t, host.Func(), inner).Int(); n != 44 {
			t.Fatal(n)
		}
		sum := bindGo(func(xs ...int) int {
			n := 0
			for _, x := range xs {
				n += x
			}
			return n
		})
		pair := bindGo(func(n int) (int, int) { return n, n + 1 })
		if n := ixgotest.Invoke(t, i, "sum", sum, pair).Int(); n != 9 {
			t.Fatal(n)
		}
		calls := 0
		sub := bindGo(func(a, b int) int { calls++; return a - b })
		f := ixgotest.Bind(t, i, "subtract")
		f.Budget = 1
		v, err := f.Call(sub)
		for steps := 0; err == x.ErrBudget && steps < 20; steps++ {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != 2 || calls != 1 {
			t.Fatalf("budgeted callback returned %v, %v after %d calls", v, err, calls)
		}
		if !bytes.Equal(data, ixgotest.Marshal(t, prog)) {
			t.Fatal("host binding changed shared program")
		}
	}
}
