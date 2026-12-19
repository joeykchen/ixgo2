package language_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestClosureScope(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"functionValue", `func add(n int)int{return n+2};func apply(f func(int)int,n int)int{return f(n)};func Frame(n int)int{return apply(add,n)}`, 7},
		{"closure", `func Frame(n int) int{inc:=func(i int){n+=i};inc(1);inc(2);return n}`, 8},
		{"returned", `func counter(n int)func()int{return func()int{n++;return n}};func Frame(n int)int{f:=counter(n);return f()*10+f()}`, 67},
		{"nested", `func counter(n int)func()func()int{return func()func()int{return func()int{n++;return n}}};func Frame(n int)int{f:=counter(n);a,b:=f(),f();return a()*10+b()}`, 67},
		{"shadow", `func Frame(n int)int{f:=func()int{return n};{n:=2;g:=func()int{return n};n++;return f()*10+g()}}`, 53},
		{"range", `func Frame(n int)int{var a,b func()int;for i:=range 2{if i==0{a=func()int{return i}}else{b=func()int{return i}}};return a()*10+b()}`, 1},
		{"for", `func Frame(n int)int{var a,b func()int;for i:=0;i<2;i++{if i==0{a=func()int{return i}}else{b=func()int{return i}}};return a()*10+b()}`, 1},
		{"nil", `func Frame(n int)int{var f func();if f==nil {f=func(){n++}};if nil!=f{f()};return n}`, 6},
		{"recursive", `func Frame(n int)int{var fact func(int)int; fact=func(n int)int{if n==0{return 1};return n*fact(n-1)};return fact(n)}`, 120},
		{"result", `func Frame(n int)(out int){f:=func(){out+=n};f();return}`, 5},
		{"capturedArray", `func Frame(n int)int{a:=[]int{n};f:=func(){a=append(a,2);a[0]++};f();return a[0]+a[1]}`, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tc.src, nil), "Frame")
			for range 2 {
				if got := ixgotest.Call(t, f, x.Int(5)).Int(); got != tc.want {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestClosureLifetime(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `func makeCounter(n int)func()int{return func()int{n++;pause();return n}}`, x.Bindings{"pause": x.Yield{}}))
	makeCounter := ixgotest.Bind(t, i, "makeCounter")
	a := ixgotest.Call(t, makeCounter, x.Int(2)).Func()
	b := ixgotest.Call(t, makeCounter, x.Int(8)).Func()
	for _, tc := range []struct {
		f    *x.Func
		want int
	}{{a, 3}, {b, 9}, {a, 4}} {
		if _, err := tc.f.Call(); !errors.Is(err, x.ErrYield) {
			t.Fatal(err)
		}
		if v, err := tc.f.Resume(); err != nil || v.Int() != tc.want {
			t.Fatalf("got %v, %v", v, err)
		}
	}
}

func TestCaptureValueReceiver(t *testing.T) {
	p := ixgotest.Compile(t, `type Score int
func (s Score) get() int { f:=func() int{return int(s)}; return f() }
func (s Score) later() (out int) { defer func(){out+=int(s)}(); return 1 }
func (s Score) counter() func() int { return func() int { s++; return int(s) } }
func frame(n int) (int,int,int,int,int,int) {
	s:=Score(n)
	a,b:=s.counter(),s.counter()
	return s.get(),s.later(),a(),b(),a(),int(s)
}`, nil)
	f := ixgotest.Func(t, p, "frame")
	for _, n := range []int{0, 1, 5, 2} {
		got := ixgotest.Call(t, f, x.Int(n)).Interface()
		if want := []any{n, n + 1, n + 1, n + 1, n + 2, n}; !reflect.DeepEqual(got, want) {
			t.Fatalf("frame(%d) = %v, want %v", n, got, want)
		}
	}
}

func TestFunctionValueRoundTrip(t *testing.T) {
	p := ixgotest.Compile(t, `
		func Counter() func()int { n:=0;return func()int{n++;return n} }
		func Use(f func()int) int{return f()}
		func Twice(f func()int) int {a:=f(); pause();return 10*a+f()}
		func Forward(f func()int)func()int{return f}
		func Wrong(f func(int)int)int{return f(1)}
		type Score int
		func WrongResult(f func()Score)Score{return f()}
		func Nil() func()int{return nil}
	`, x.Bindings{"pause": x.Yield{}})
	i := ixgotest.New(t, p)
	value := ixgotest.Invoke(t, i, "Counter")
	next := value.Func()
	use := ixgotest.Bind(t, i, "Use")
	if ixgotest.Call(t, next).Int() != 1 || ixgotest.Call(t, next).Int() != 2 || ixgotest.Call(t, use, value).Int() != 3 {
		t.Fatal("counter was not shared")
	}
	for _, bad := range []*x.Func{ixgotest.Func(t, p, "Use"), ixgotest.Bind(t, i, "Wrong"), ixgotest.Bind(t, i, "WrongResult")} {
		if _, err := bad.Call(value); err == nil {
			t.Fatal("accepted foreign or incompatible closure")
		}
	}
	if _, err := use.Call(ixgotest.Invoke(t, i, "Nil")); err == nil {
		t.Fatal("accepted nil callback without signature ownership")
	}
	forwarded := ixgotest.Invoke(t, i, "Forward", value)
	twice := ixgotest.Bind(t, i, "Twice")
	if _, err := twice.Call(forwarded); err != x.ErrYield {
		t.Fatal(err)
	}
	if _, err := twice.Call(value); err != x.ErrBusy {
		t.Fatal(err)
	}
	if got, err := twice.Resume(); err != nil || got.Int() != 45 {
		t.Fatal(got, err)
	}
	if ixgotest.Call(t, next).Int() != 6 {
		t.Fatal("callback resumed twice")
	}
}

func TestFunctionValueSignatures(t *testing.T) {
	p := ixgotest.Compile(t, `
		func add(n int) int {return n+2}
		func Get() func(int)int{return add}
		func Apply(n int,f func(x int)int) int {return f(n)}
		func Wrapper() func(func(int)int)int {return func(f func(int)int)int{return f(3)}}
		func Wrong(f func(func(bool)int)int)int{return 0}
	`, nil)
	i := ixgotest.New(t, p)
	add := ixgotest.Invoke(t, i, "Get")
	if got := ixgotest.Invoke(t, i, "Apply", x.Int(2), add); got.Int() != 4 {
		t.Fatal(got)
	}
	wrapper := ixgotest.Invoke(t, i, "Wrapper")
	if _, err := ixgotest.Bind(t, i, "Wrong").Call(wrapper); err == nil {
		t.Fatal("nested signature mismatch accepted")
	}
	if got := ixgotest.Call(t, wrapper.Func(), add); got.Int() != 5 {
		t.Fatal(got)
	}
}

func TestFunctionValueNestedResume(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		func Make() func()int { n:=0; return func()int{ n++; pause(); return n } }
		func Use(f func()int) int { return 10+f() }
	`, x.Bindings{"pause": x.Yield{}}))
	value := ixgotest.Invoke(t, i, "Make")
	use := ixgotest.Bind(t, i, "Use")
	use.Budget = 1
	for attempt := 1; attempt <= 3; attempt++ {
		out, err := use.Call(value)
		yields := 0
		for steps := 0; steps < 50 && (err == x.ErrBudget || err == x.ErrYield); steps++ {
			if err == x.ErrYield {
				yields++
				if attempt == 1 {
					if err := use.Cancel(); err != nil {
						t.Fatal(err)
					}
					break
				}
			}
			out, err = use.Resume()
		}
		if yields != 1 || attempt != 1 && (err != nil || out.Int() != 10+attempt) {
			t.Fatalf("attempt %d: %d yields, got %v, %v", attempt, yields, out, err)
		}
	}
}

func TestBindCallback(t *testing.T) {
	p := ixgotest.Compile(t, `
    func makeValues() []any {
        var nilFn func()
        n:=3
        return []any{func()int{n++;return n},nilFn,42,func(**int){}}
    }
    func use(f func()int)int{return f()}
    `, nil)
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	values := ixgotest.Invoke(t, a, "makeValues").Anys()
	for _, v := range values[1:] {
		if _, err := a.BindCallback(v); err == nil {
			t.Fatal("accepted nil, non-function or private parameter")
		}
	}
	if _, err := b.BindCallback(values[0]); err == nil {
		t.Fatal("foreign callback")
	}
	callback, err := a.BindCallback(values[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Call(t, callback.Func()).Int(); got != 4 {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, a, "use", callback).Int(); got != 5 {
		t.Fatal(got)
	}
}
