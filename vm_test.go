package ixgo2_test

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestLanguage(t *testing.T) {
	for _, tt := range []struct {
		name, src string
		want      any
	}{
		{"swap", `func f() int { a,b:=1,2; a,b=b,a; return 10*a+b }`, 21},
		{"indexedSwap", `func f() int { a:=[]int{10,20}; i:=0; i,a[i]=1,a[1];return a[0]+i }`, 21},
		{"rangeAlias", `func f() int { a:=[]int{42};var v int;for a[0],v=range a{};return v }`, 42},
		{"rangeHeader", `func f() int { a:=[]int{2,3,5}; s:=0;for i,v:=range a{a=nil;s+=v+i};return s }`, 13},
		{"mutableBound", `func f() int { n:=8; i:=0;for ;i<n;i++{ n-- };return i }`, 4},
		{"effectfulBound", `var n int; func limit()int{n++;return 4};func f() int { for i:=0;i<limit();i++{};return n }`, 5},
		{"negativeRange", `func f() int { s:=0;for i:=range -2{s+=i};return s }`, 0},
		{"varZero", `func f() int { s:=0;for range 8 {var n int;n++;s+=n};return s }`, 8},
		{"shadow", `func f() int {x:=1; if x:=3; x>1{x++};return x}`, 1},
		{"numeric", `func f() int { n:= -12; n /=5; n *=7; n %= 5; return n }`, -4},
		{"bitwise", `func f() int {n:=12;n &^= 4;n<<=3;n>>=2;n^=3;return ^n}`, -20},
		{"logic", `var n int;func bump()bool{n++;return true};func f()int{a:=false;_ = a&&bump();if !a||bump(){n+=3};if !(!a&&bump()) {n=0};return n}`, 4},
		{"string", `func f() string {s:="云";if len(s)==3&&s>"a"{s+="朵"};return s}`, "云朵"},
		{"nil", `func nothing()[]int{return nil};func f()bool{var s []int;s=[]int(nil);return s==nil&&nil==nothing()&&[]float64{}!=nil}`, true},
		{"slice", `func f() int {a:=make([]int,1,4);a[0]++;a=append(a,5);a[1]*=2;return a[0]+a[1]+len(a)+cap(a)}`, 17},
		{"floatSlice", `func f() []float64 {xs:=[]float64{1,2};for i,v:=range xs {xs[i]=v+float64(i)};return append(xs,5.5)}`, []float64{1, 3, 5.5}},
		{"switch", `func f()int {s:=0;for i:=range 7{switch i{default:s+=2;case 0,2:continue;case 4:break};s++};return s}`, 13},
		{"switchExpr", `func f()int{switch n:=3;{case n>5:return 1;case n<4:return 2;default:return 3}}`, 2},
		{"callMutation", `var g=1;func set()int{g=10;return 3};func f()int{g+=set();return g}`, 13},
		{"blankResult", `func v()int{return 99};func zero()(_ int){return};func f()int{v();return zero()}`, 0},
		{"namedResult", `func f()(x int){ x+=9;return }`, 9},
		{"math", `import "math";func f() bool {v:= -4.0;return math.Abs(v)==4&&math.Pi>3.1415926535897932&&math.Mod(v,3)== -1}`, true},
		{"order", `var n int;func next()int{n++;return n};func add(a,b int)int{return a*10+b};func f()int{return add(next(),add(next(),next()))}`, 33},
		{"constant", `const(a=iota+1;b;c);func f()int{return a*100+b*10+c}`, 123},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tt.src, nil), "f")
			if got := ixgotest.Call(t, f).Interface(); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFloatBranches(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func flags(a,b float64)int{
  n:=0
  if a<b{n|=1}; if a<=b{n|=2}; if a==b{n|=4}; if a>b{n|=8}; if a>=b{n|=16}; if a!=b{n|=32}
  if !(a<b){n|=64}; if !(a>=b){n|=128}
  return n
 }`, nil), "flags")
	for _, a := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), math.Copysign(0, -1), 0, 1, -2} {
		for _, b := range []float64{0, math.NaN(), -2, 1} {
			want := 0
			for i, ok := range []bool{a < b, a <= b, a == b, a > b, a >= b, a != b, !(a < b), !(a >= b)} {
				if ok {
					want |= 1 << i
				}
			}
			if got := ixgotest.Call(t, f, x.Float(a), x.Float(b)).Int(); got != want {
				t.Fatalf("flags(%v,%v)=%d want %d", a, b, got, want)
			}
		}
	}
}

func TestInstanceInitialization(t *testing.T) {
	p := ixgotest.Compile(t, `var a=b+initial(); var b=3; var data=[]int{1};func initial()int{return 2}
 func init(){a*=2};func init(){a++}
 func tick()int{a++;data[0]++;return a+data[0]}`, nil)
	i, j := ixgotest.New(t, p), ixgotest.New(t, p)
	if v, ok := i.Global("a"); !ok || v.Int() != 11 {
		t.Fatal(v, ok)
	}
	if err := i.SetGlobal("a", x.Float(1)); err == nil {
		t.Fatal("accepted wrong global type")
	}
	if err := i.SetGlobal("a", x.Int(20)); err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Invoke(t, i, "tick").Int(); got != 23 {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, j, "tick").Int(); got != 14 {
		t.Fatal(got)
	}
	if _, err := j.Bind("init"); err == nil {
		t.Fatal("public init")
	}
}

func TestStackReuse(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func poison(i int)[]int{return []int{i}}
 func compute(i int)int{return i+1};func f()int{poison(1);return compute(1)}`, nil), "f")
	if v := ixgotest.Call(t, f); v != x.Int(2) {
		t.Fatalf("stale register: %#v", v)
	}
}

func TestBudgetAndRecursion(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func fib(n int)int{if n<2{return n};return fib(n-1)+fib(n-2)}`, nil), "fib")
	f.Budget = 7
	v, err := f.Call(x.Int(12))
	n := 0
	for errors.Is(err, x.ErrBudget) && n < 2000 {
		n++
		if _, e := f.Call(x.Int(1)); e != x.ErrBusy {
			t.Fatalf("busy = %v", e)
		}
		v, err = f.Resume()
	}
	if err != nil || v.Int() != 144 || n < 2 {
		t.Fatalf("got %v, %v after %d resumes", v, err, n)
	}
	if _, err = f.Resume(); err != x.ErrIdle {
		t.Fatal(err)
	}
	if _, err = f.Call(x.Int(40)); err != x.ErrBudget {
		t.Fatal(err)
	}
	if err = f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if ixgotest.Call(t, f, x.Int(1)).Int() != 1 {
		t.Fatal("cancel failed")
	}
}

func TestSliceArguments(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func advance(x,dx []float64,dt float64) {for i:=range x{x[i]+=dx[i]*dt}}`, nil), "advance")
	positions := []float64{1, 2, 3}
	ixgotest.Call(t, f, x.Floats(positions), x.Floats([]float64{-1, 0, 1}), x.Float(0.5))
	if !reflect.DeepEqual(positions, []float64{0.5, 2, 3.5}) {
		t.Fatal(positions)
	}
}

func TestRuntimeErrors(t *testing.T) {
	src := `func div(n int)int{return 12/n}
 func boom() {bad()}
 func loop(){loop()}
 func index(s []int)int{return s[2]}
 func shift(n int) int {return 1<<n}`
	i := ixgotest.New(t, ixgotest.Compile(t, src, x.Bindings{"bad": func() { panic("host error") }}))
	for _, tt := range []struct {
		name, line string
		args       []x.Value
	}{
		{"div", "2", []x.Value{x.Int(0)}}, {"boom", "3", nil}, {"loop", "4", nil},
		{"index", "5", []x.Value{x.Ints([]int{1})}}, {"shift", "6", []x.Value{x.Int(-1)}},
	} {
		f := ixgotest.Bind(t, i, tt.name)
		_, err := f.Call(tt.args...)
		if err == nil || !strings.Contains(err.Error(), "script.go:"+tt.line+":") {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if tt.name == "div" && ixgotest.Call(t, f, x.Int(3)).Int() != 4 {
			t.Fatal("recovery failed")
		}
	}
	if _, err := ixgotest.Bind(t, i, "div").Call(x.String("2")); err == nil {
		t.Fatal("argument type")
	}
	if _, err := ixgotest.Bind(t, i, "div").Call(); err == nil {
		t.Fatal("arity")
	}
}

func TestRejectUnsupported(t *testing.T) {
	for _, s := range []string{
		`import "os";func f(){os.Getpid()}`, `func f()int{return "bad"}`,
		`func f(){for{break missing}}`,
		`func f(){_ = make(map[int][1<<28]int)}`, `func f(){_ = func(a ...[1<<28]int){}}`,
		`func f(a ...[][1<<28]int){}`, `func f()(int,int){return 1}`,
	} {
		if _, err := compiler.Compile("bad.go", "package main\n"+s, nil); err == nil || !strings.Contains(err.Error(), "bad.go:") {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestBoundCallsDoNotAllocate(t *testing.T) {
	for _, src := range []string{
		`func f(n int)int{for i:=0;i<n;i++{if i&1==0{continue}};return n}`,
		`func f(n int)int{return host(n)}`,
		`type Marker struct{}
        func(m Marker) Count(n int)int{if n==0{return 0};return 1+m.Count(n-1)}
        func f(n int)int{return Marker{}.Count(n)}`,
	} {
		f := ixgotest.Func(t, ixgotest.Compile(t, src, x.Bindings{"host": func(n int) int { return n }}), "f")
		if a := testing.AllocsPerRun(100, func() {
			v, err := f.Call(x.Int(1))
			if err != nil || v.Int() != 1 {
				panic("bad call")
			}
		}); a != 0 {
			t.Fatalf("allocations/call: %v", a)
		}
	}
}

func TestBoolComparisons(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func flags(a,b bool) int {
		eq,ne := a==b, a!=b
		mask := 0
		if a==b { mask |= 1 }; if a!=b { mask |= 2 }
		if eq { mask |= 4 }; if ne { mask |= 8 }
		return mask
	}`, nil), "flags")
	for _, a := range []bool{false, true} {
		for _, b := range []bool{false, true} {
			want := 10
			if a == b {
				want = 5
			}
			if got := ixgotest.Call(t, f, x.Bool(a), x.Bool(b)); got != x.Int(want) {
				t.Fatalf("flags(%v, %v) = %v, want %d", a, b, got.Interface(), want)
			}
		}
	}
}

func TestSingleStepHostCall(t *testing.T) {
	calls := 0
	p := ixgotest.Compile(t, `func f(n int) int { return host(n+1)*2 }`, x.Bindings{
		"host": func(n int) int { calls++; return n + 10 },
	})
	f := ixgotest.Func(t, p, "f")
	f.Budget = 1
	// Add, call, multiply, return. A suspension must not repeat a host effect.
	v, err := f.Call(x.Int(3))
	for step, want := range []int{0, 1, 1} {
		if err != x.ErrBudget || calls != want {
			t.Fatalf("step %d: %v, host called %d times, want %d", step+1, err, calls, want)
		}
		v, err = f.Resume()
	}
	if err != nil || v != x.Int(28) || calls != 1 {
		t.Fatalf("result %v, error %v, host called %d times", v.Interface(), err, calls)
	}
}

func TestFaultAfterArithmetic(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func f(n int) int {
		v:=n+1
		return v/n
	}`, nil), "f")
	if _, err := f.Call(x.Int(0)); err == nil || !strings.Contains(err.Error(), "script.go:4:") {
		t.Fatalf("division source location: %v", err)
	}
	if got := ixgotest.Call(t, f, x.Int(1)); got != x.Int(2) {
		t.Fatal(got)
	}
}

func TestPublicScalarResults(t *testing.T) {
	p := ixgotest.Compile(t, `var n int; var x float64; var b bool; var s string
func f()(int,float64,bool,string){return i(), fl(), ok(), text()}`, x.Bindings{
		"i":    func() int { return 13 },
		"fl":   func() float64 { return 1.5 },
		"ok":   func() bool { return true },
		"text": func() string { return "ok" },
	})
	i := ixgotest.New(t, p)
	for name, want := range map[string]x.Value{"n": x.Int(0), "x": x.Float(0), "b": x.Bool(false), "s": x.String("")} {
		if got, ok := i.Global(name); !ok || got != want {
			t.Fatalf("global %s: %#v", name, got)
		}
	}
	got := ixgotest.Invoke(t, i, "f").Results()
	if want := []x.Value{x.Int(13), x.Float(1.5), x.Bool(true), x.String("ok")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestNumericFrameReuse(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func f(n int) int {
		var x int
		if n>0 {x=7}
		return x+12/n
	}`, nil), "f")
	for range 2 {
		if ixgotest.Call(t, f, x.Int(1)) != x.Int(19) || ixgotest.Call(t, f, x.Int(-1)) != x.Int(-12) {
			t.Fatal("local or literal changed between calls")
		}
		f.Budget = 1
		if _, err := f.Call(x.Int(3)); err != x.ErrBudget {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
		f.Budget = x.DefaultBudget
		if ixgotest.Call(t, f, x.Int(2)) != x.Int(13) {
			t.Fatal("lost literals on cancel")
		}
		if _, err := f.Call(x.Int(0)); err == nil {
			t.Fatal("missing divide by zero error")
		}
	}
}
