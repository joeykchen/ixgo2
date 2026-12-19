package ixgo2_test

import (
	_ "embed"
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/testdata/arrayconv"
	"github.com/joeykchen/ixgo2/testdata/methodexpr"
	"github.com/joeykchen/ixgo2/testdata/named"
	"github.com/joeykchen/ixgo2/testdata/parity"
	"github.com/joeykchen/ixgo2/xgo"
)

// Compile exactly the source used by the native Go reference functions.
//
//go:embed testdata/parity/script.go
var paritySource []byte

func compileParity(t *testing.T, src []byte) (*x.Instance, *x.Instance) {
	t.Helper()
	p, err := compiler.Compile("script.go", string(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	xp, err := (xgo.Host{}).Compile(map[string][]byte{"script.xgo": src})
	if err != nil {
		t.Fatal(err)
	}
	return ixgotest.New(t, p), ixgotest.New(t, xp)
}

func TestThreeWayParity(t *testing.T) {
	i, xi := compileParity(t, paritySource)
	for _, tc := range []struct {
		name   string
		native func(int, int) any
	}{
		{"Arithmetic", func(a, b int) any { return parity.Arithmetic(a, b) }},
		{"Numeric", func(a, b int) any { return parity.Numeric(a, b) }},
		{"Nested", func(a, b int) any { return parity.Nested(a, b) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goFn, xgoFn := ixgotest.Bind(t, i, tc.name), ixgotest.Bind(t, xi, tc.name)
			fast := checkParity(t, goFn, xgoFn, tc.native)

			// Observe real call boundaries on the mixed-register path. The VM
			// charges the same instruction budget even when it elides a frame.
			seen := map[string]bool{}
			xi.SetFuncHook(nil, func(d x.DebugInfo) { seen[d.Function] = true })
			defer xi.SetFuncHook(nil, nil)
			traced := checkParity(t, frames.Mixed(t, goFn), frames.Mixed(t, xgoFn), tc.native)
			if fast != traced {
				t.Fatalf("XGo steps: scalar=%d traced=%d", fast, traced)
			}
			if tc.name == "Nested" && !(seen["pair"] && seen["add"] && seen["half"]) {
				t.Fatalf("missing nested call boundaries: %v", seen)
			}
		})
	}
}

func checkParity(t *testing.T, goFn, xgoFn *x.Func, native func(int, int) any) int {
	t.Helper()
	inputs := []int{-101, -7, -2, -1, 0, 1, 2, 7, 101}
	steps := 0
	for _, a := range inputs {
		for _, b := range inputs {
			want := native(a, b)
			for _, budget := range []int{x.DefaultBudget, 1, 5} {
				n := checkCalls(t, goFn, xgoFn, want, budget, x.Int(a), x.Int(b))
				if budget == 1 {
					steps += n
				}
			}
		}
	}
	return steps
}

func checkCalls(t *testing.T, goFn, xgoFn *x.Func, want any, budget int, args ...x.Value) int {
	t.Helper()
	check := func(path string, fn *x.Func) int {
		t.Helper()
		v, n, err := frames.Invoke(fn, budget, args...)
		if err != nil || v.Interface() != want {
			t.Fatalf("%s%v budget=%d: got %v, %v, want %v", path, args, budget, v.Interface(), err, want)
		}
		return n
	}
	check("Go", goFn)
	return check("XGo", xgoFn)
}

//go:embed testdata/named/script.go
var namedSource []byte

func TestNamedNumericParity(t *testing.T) {
	checkNamed(t, paritySource, map[string]func(int) any{
		"Division":        nativeCase(parity.Division),
		"CompareDivision": nativeCase(parity.CompareDivision),
	})
}

func TestNamedInterfaceParity(t *testing.T) {
	checkNamed(t, namedSource, map[string]func(int) any{
		"Constant":       nativeCase(named.Constant),
		"Variable":       nativeCase(named.Variable),
		"Parameter":      nativeCase(named.Parameter),
		"Reverse":        nativeCase(named.Reverse),
		"Distinct":       nativeCase(named.Distinct),
		"Switch":         nativeCase(named.Switch),
		"AliasParameter": nativeCase(named.AliasParameter),
		"Same":           nativeCase(named.Same),
		"Original":       nativeCase(named.Original),
	})
}

func nativeCase[T any](fn func(int) T) func(int) any {
	return func(n int) any { return fn(n) }
}

func checkNamed(t *testing.T, src []byte, cases map[string]func(int) any) {
	t.Helper()
	i, xi := compileParity(t, src)
	for name, native := range cases {
		t.Run(name, func(t *testing.T) {
			goFn, xgoFn := ixgotest.Bind(t, i, name), ixgotest.Bind(t, xi, name)
			for _, budget := range []int{x.DefaultBudget, 1, 1000} {
				for _, n := range []int{0, 1, 5, 2} {
					checkCalls(t, goFn, xgoFn, native(n), budget, x.Int(n))
				}
			}
		})
	}
}

func TestMethodValues(t *testing.T) {
	p := ixgotest.Compile(t, `import "errors"
    type S struct {v int}
    type Outer struct {S}
    func (s *S) increment(n int){s.v+=n}
    func (s S) next()(int,int){s.v++;return s.v,s.v+1}
    func (s S) plus(n int)int{return s.v+n}
    func makeNext()func()(int,int){s:=S{2};f:=s.next;s.v=99;return f}
    func run()(int,int,int,int,int,string) {
        o:=Outer{S{2}}
        inc:=o.increment; f:=o.next; inc(3)
        g:=S.plus; a,b:=f()
        (*S).increment(&o.S,2)
        err:=errors.New("ok");msg:=err.Error;err=nil
        return a,b,o.v,g(o.S,1),S.plus(o.S,2),msg()
    }
    func fail()(ok bool){defer func(){ok=recover()!=nil}(); var e error; _=e.Error;return false}
    `, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 1
	v, err := f.Call()
	for n := 0; n < 400 && err == x.ErrBudget; n++ {
		v, err = f.Resume()
	}
	if err != nil || !reflect.DeepEqual(v.Interface(), []any{3, 4, 7, 8, 9, "ok"}) {
		t.Fatal(v.Interface(), err)
	}
	method := ixgotest.Invoke(t, i, "makeNext").Func()
	for range 2 {
		if got := ixgotest.Call(t, method).Interface(); !reflect.DeepEqual(got, []any{3, 4}) {
			t.Fatal(got)
		}
	}
	if !ixgotest.Invoke(t, i, "fail").Bool() {
		t.Fatal("nil interface")
	}
}

//go:embed testdata/methodexpr/script.go
var methodExprSource string

func TestMethodExpressionParity(t *testing.T) {
	p, err := compiler.Compile("script.go", methodExprSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := ixgotest.Func(t, p, "Exercise")
	for _, budget := range []int{x.DefaultBudget, 1} {
		f.Budget = budget
		for n := 0; n < 7; n++ {
			v, err := f.Call(x.Int(n))
			for steps := 0; steps < 1000 && err == x.ErrBudget; steps++ {
				v, err = f.Resume()
			}
			if want := methodexpr.Exercise(n); err != nil || !slices.Equal(v.Ints(), want) {
				t.Fatalf("input %d, budget %d: got %v, %v, want %v", n, budget, v.Interface(), err, want)
			}
		}
	}
}

func TestSpawnPromotedMethodExpression(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Box[T any] struct{v T}
	func(b Box[T]) Send(ch chan<- T){ch<-b.v}
	type Holder struct{Box[int]}
	func run()int{
		ch:=make(chan int)
		h:=Holder{Box[int]{41}}
		go Holder.Send(h,ch)
		h.v++
		x:=<-ch
		send:=(*Holder).Send
		go send(&h,ch)
		return x+ <-ch
	}`, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 83 {
		t.Fatal(got)
	}
}

//go:embed testdata/arrayconv/script.go
var arraySource string

func TestArrayConversions(t *testing.T) {
	p, err := compiler.Compile("script.go", arraySource, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkArrayConversions(t, p)
	checkArrayConversions(t, ixgotest.RoundTrip(t, p))
}

func checkArrayConversions(t *testing.T, p *x.Program) {
	t.Helper()
	inst := ixgotest.New(t, p)
	run, empty, bounds := ixgotest.Bind(t, inst, "Exercise"), ixgotest.Bind(t, inst, "Empty"), ixgotest.Bind(t, inst, "Bounds")
	for _, budget := range []int{x.DefaultBudget, 1} {
		exec := func(f *x.Func, args ...x.Value) x.Value {
			t.Helper()
			f.Budget = budget
			v, err := f.Call(args...)
			for i := 0; i < 2000 && err == x.ErrBudget; i++ {
				v, err = f.Resume()
			}
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		if !exec(empty).Bool() || !arrayconv.Empty() {
			t.Fatal("nil or empty conversion")
		}
		for n := 0; n < 9; n++ {
			if got, want := exec(run, x.Int(n)).Ints(), arrayconv.Exercise(n); !slices.Equal(got, want) {
				t.Fatalf("Exercise(%d): %v, want %v", n, got, want)
			}
			if got, want := exec(bounds, x.Int(n)).Text(), arrayconv.Bounds(n); got != want {
				t.Fatalf("Bounds(%d): %q, want %q", n, got, want)
			}
		}
	}

	view := ixgotest.Invoke(t, inst, "Share").Ints()
	before, _ := inst.Global("global")
	view[0]++
	if before.Interface() == [2]int{view[0], view[1]} {
		t.Fatal("global read retained a mutable array")
	}
	if err := inst.SetGlobal("global", ixgotest.Invoke(t, inst, "Reset")); err != nil || !slices.Equal(view, []int{10, 11}) {
		t.Fatalf("SetGlobal detached view %v: %v", view, err)
	}
}
