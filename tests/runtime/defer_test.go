package runtime_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestDefers(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      any
	}{
		{"named", `func f(n int)(out int){defer func(){out++}();return n}`, 4},
		{"multi", `func f(n int)(a,b int){defer func(){a+=b;b++}();return n,4}`, []any{7, 5}},
		{"args", `func f(n int)(a int){defer func(v int){a=a*10+v}(n);n++;defer func(){a=a*10+n}();n++;return}`, 53},
		{"loop", `func f(n int)(a int){for i:=0;i<n;i++{defer func(){a=a*10+i}()};return}`, 210},
		{"recursion", `func f(n int)(out int){if n==0{return 1};defer func(){out*=n}();return f(n-1)}`, 6},
		{"nested", `func f(n int)(out int){defer func(){defer func(){out*=2}();out++}();return n}`, 8},
		{"discard", `var a int;func add(n int)int{a+=n;return 100};func f(n int)(out int){defer func(){out+=a}();defer add(n);return 9}`, 12},
		{"method", `type S struct{n int}; func(s *S)add(n int){s.n+=n}; var g S;func work(){defer g.add(1);g.n=4};func f(n int)int{work();return g.n}`, 5},
		{"functionValue", `func f(n int)(out int){fn:=func(){out=1}; defer fn();fn=func(){out=2};return n}`, 1},
		{"structCopy", `type S struct{n int}; func(s *S)add(){s.n++};func work()S{s:=S{2};defer s.add();return s};func f(n int)int{s:=work();return s.n}`, 2},
		{"loopEarlyReturn", `func f(n int)(out int){for i:=0;i<n;i++{if i>0{return};defer func(){out++}()};return}`, 1},
		{"scalarCopy", `type C int;func(c *C)inc(){*c++};func f(n int)C{c:=C(n);defer c.inc();return c}`, 3},
		{"loopMethod", `type S struct{x int};var g int;func(s *S)save(){g=g*10+s.x};func work(){for i:=1;i<4;i++{var s S;defer s.save();s.x=i}};func f(n int)int{work();return g}`, 321},
		{"loopMethodScalar", `type C int;var g int;func(c *C)save(){g=g*10+int(*c)};func work(){for i:=1;i<4;i++{c:=C(i);defer c.save()}};func f(n int)int{work();return g}`, 321},
		{"loopMethodInit", `type S struct{x int};var g int;func(s *S)save(){g=g*10+s.x};func work(){for s:=(S{1});s.x<4;s.x++{defer s.save()}};func f(n int)int{work();return g}`, 321},
		{"loopMethodOuter", `type S struct{x int};var g int;func(s *S)save(){g=g*10+s.x};func work(){var s S;for i:=1;i<4;i++{defer s.save();s.x=i}};func f(n int)int{work();return g}`, 333},
		{"loopMethodForward", `type S struct{x int};var g int;func(s *S)save(){g=g*10+s.x};func(s *S)later(){defer s.save()};func work(){v:=S{};for i:=1;i<4;i++{s:=v;defer s.later();s.x=i};g=v.x};func f(n int)int{work();return g}`, 321},
		{"conditional", `func f(n int)(out int){if n<0{defer func(){out++}()};return n}`, 3},
		{"map", `func f(n int)int{m:=map[int]int{n:2}; func(){defer delete(m,n)}();return len(m)}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tc.src, nil), "f")
			if got := ixgotest.Call(t, f, x.Int(3)).Interface(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNilFunctionPanic(t *testing.T) {
	p := ixgotest.Compile(t, `
	func call(later bool) (ok bool) {
		var f func()
		defer func() {
			_, typed := recover().(error)
			ok = ok && typed
		}()
		if later {
			defer f()
			return true // The call must not panic until after this assignment.
		}
		ok = true
		f()
		return false
	}
	func run() bool { return call(false) && call(true) }
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestDeferredUnwind(t *testing.T) {
	for _, tc := range []struct{ expr, message string }{
		{`panic("bad")`, "bad"},
		{`defer panic("delayed")`, "delayed"},
		{`var a int;_ = 5/a`, "divide by zero"},
		{`var fn func();defer fn()`, "nil pointer dereference"},
		{`defer func(){panic("second")}();panic("first")`, "second"},
	} {
		var seen []int
		p := ixgotest.Compile(t, `func inner(){n:=2;defer save(n);n++;defer pause();`+tc.expr+`};func f(){defer save(1);inner();save(0)}`, x.Bindings{"save": func(v int) { seen = append(seen, v) }, "pause": x.Yield{}})
		f := ixgotest.Func(t, p, "f")
		f.Budget = 1
		for range 2 {
			seen = nil
			_, err := f.Call()
			yields := 0
			for n := 0; n < 100 && (errors.Is(err, x.ErrBudget) || errors.Is(err, x.ErrYield)); n++ {
				if errors.Is(err, x.ErrYield) {
					yields++
				}
				_, err = f.Resume()
			}
			if err == nil || !strings.Contains(err.Error(), tc.message) || !reflect.DeepEqual(seen, []int{2, 1}) || yields != 1 {
				t.Fatalf("%s: %v, seen %v, yields %d", tc.expr, err, seen, yields)
			}
		}
	}
}
func TestDeferredHostPanic(t *testing.T) {
	seen := 0
	p := ixgotest.Compile(t, `func f(){defer save();bad()}`, x.Bindings{"save": func() { seen++ }, "bad": func() { panic("host") }})
	f := ixgotest.Func(t, p, "f")
	f.PropagateHostPanics = true
	defer func() {
		if got := recover(); got != "host" || seen != 1 {
			t.Fatalf("%v, seen %d", got, seen)
		}
	}()
	f.Call()
}
func TestDeferredYield(t *testing.T) {
	p := ixgotest.Compile(t, `func f()(n int){defer func(){n++;pause();n++}();return 5}`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Func(t, p, "f")
	for round := 0; round < 2; round++ {
		if _, err := f.Call(); !errors.Is(err, x.ErrYield) {
			t.Fatal(err)
		}
		if round == 0 {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if got, err := f.Resume(); err != nil || got.Int() != 7 {
			t.Fatal(got, err)
		}
	}
}

func TestPanicTypeIdentity(t *testing.T) {
	p := ixgotest.Compile(t, `
		type T int
		type Alias = T
		func catch(which int) (ok bool) {
			defer func() {
				r := recover()
				if which == 3 {
					v, asserted := r.(*T)
					ok = asserted && v == nil
					return
				}
				v, asserted := r.(T)
				ok = asserted && v == 42
			}()
			switch which {
			case 0: panic(T(42))
			case 1: defer panic(Alias(42))
			case 2: var v any = T(42); panic(v)
			case 3: panic((*T)(nil))
			}
			return
		}
	`, nil)
	f := ixgotest.Func(t, p, "catch")
	for which := 0; which <= 3; which++ {
		v, err := f.Call(x.Int(which))
		if err != nil || !v.Bool() {
			t.Errorf("case %d: catch = %v, %v", which, v, err)
		}
	}
}

func TestPanicMessage(t *testing.T) {
	p := ixgotest.Compile(t, `
		type Label string
		type Data struct{ N int }
		func label(){ panic(Label("a\nb")) }
		func opaque(){ panic(Data{7}) }
		func empty(){ panic((*any)(nil)) }
	`, nil)
	i := ixgotest.New(t, p)
	for name, want := range map[string]string{
		"label": `main.Label("a\nb")`, "opaque": "(main.Data)", "empty": "(*interface {}) 0x0",
	} {
		var observed string
		i.SetPanic(func(info *x.PanicInfo) { observed = info.Message() })
		_, err := ixgotest.Bind(t, i, name).Call()
		var pe *x.PanicError
		if !errors.As(err, &pe) || observed != want || pe.Message() != want || !strings.HasSuffix(err.Error(), " in "+name+": "+want) {
			t.Errorf("%s: observed %q, error %v, want %q", name, observed, err, want)
		}
	}
}
