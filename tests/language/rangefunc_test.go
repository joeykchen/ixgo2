package language_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRangeFunc(t *testing.T) {
	const three = `func seq(y func(int) bool){for i:=1;i<=3;i++{if !y(i){break}}};`
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"zero", `func each(y func() bool){y();y()};func f()int{n:=1;for range each{n*=3};return n}`, 9},
		{"transfer", three + `func f()int{n:=0;for i:=range seq{if i==1{continue};n+=i;break};return n}`, 2},
		{"method", `type N int;func(n N)Each(y func(int)bool){y(int(n))};func f()int{n:=0;for v:=range N(5).Each{n+=v};return n}`, 5},
		{"methodExpr", `type Y func(int)bool;func(y Y)Each(){if y(42){y(8)}};func f()int{n:=0;for v:=range Y.Each{n+=v;break};return n}`, 42},
		{"indirect", `func seq(x int)func(func(int)bool){return func(y func(int)bool){y(x)}};func f()int{n:=4;for v:=range seq(n){n+=v};return n}`, 8},
		{"pair", `func seq(y func(int,int)bool){y(1,8)};func f()int{a:=[]int{0,0};i:=0;for i,a[i]=range seq{};return i+a[0]}`, 9},
		{"boxed", three + `func f()int{var v any;for v=range seq{};return v.(int)}`, 3},
		{"capture", three + `func f()(n int){for i:=range seq{defer func(){n=n*10+i}()};return}`, 321},
		{"shared", three + `func f()(n int){var i int;for i=range seq{defer func(){n=n*10+i}()};return}`, 333},
		{"nested", three + `func f()(n int){defer func(){n+=2}();for i:=range seq{for j:=range seq{defer func(){n+=i*j}()}};defer func(){n*=3}();return 1}`, 41},
		{"discard", three + `var sum int;func add(n int)(int,int){sum+=n;return 9,9};func f()(n int){defer func(){n+=sum}();for i:=range seq{defer add(i)};return 1}`, 7},
		{"recover", three + `func f()(n int){for i:=range seq{defer func(){if recover()!=nil{n+=i}}();if i==2{panic(5)}};return 0}`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{x.DefaultBudget, 1} {
				f := ixgotest.Func(t, p, "f")
				f.Budget = budget
				v, err := f.Call()
				for n := 0; n < 2000 && err == x.ErrBudget; n++ {
					v, err = f.Resume()
				}
				if err != nil || v.Int() != tc.want {
					t.Fatalf("budget %d: got %v, %v; want %d", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}

func TestRangeFuncCancel(t *testing.T) {
	var seen []int
	p := ixgotest.Compile(t, `
var held func(int) bool
func seq(y func(int) bool) {held=y; y(3); y(4)}
func late(){held(9)}
func f(){for v:=range seq{defer record(v); pause()}}
`, x.Bindings{"record": func(n int) { seen = append(seen, n) }, "pause": x.Yield{}})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "f")
	late := ixgotest.Bind(t, i, "late")
	for round := 0; round < 2; round++ {
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if round == 0 {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := f.Resume(); err != x.ErrYield || len(seen) != 0 {
				t.Fatalf("deferred too early: %v %v", seen, err)
			}
			if _, err := f.Resume(); err != nil || !slices.Equal(seen, []int{4, 3}) {
				t.Fatalf("late defer: %v %v", seen, err)
			}
		}
		if _, err := late.Call(); err == nil || !strings.Contains(err.Error(), "after loop exit") {
			t.Fatalf("escaped yield: %v", err)
		}
	}
}

func TestRangeFuncMisuse(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`func seq(y func()bool){y();y()};func f(){for range seq{break}}`, "after loop exit"},
		{`func seq(y func()bool){defer func(){_=recover()}();y()};func f(){for range seq{panic(1)}}`, "recovered a loop body panic"},
		{`var held func()bool;func seq(y func()bool){held=y;y()};func f(){for range seq{held()}}`, "active"},
	} {
		f := ixgotest.Func(t, ixgotest.Compile(t, tc.src, nil), "f")
		if _, err := f.Call(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.src, err)
		}
	}
}

func TestIteratorReturns(t *testing.T) {
	const seq = `
		func seq(y func(int)bool){for i:=range 4{if !y(i){return}};panic("missed break")}
	`
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"void", `var n int;func early(){for range seq{defer func(){n++}();return};n=99}
		func f()int{early();return n}`, 1},
		{"tuple", `func helper(x int)(int,int){return x+2,x+4}
		func pair()(any,int){for i:=range seq{if i==2{return helper(i)}};return nil,0}
		func f()int{a,b:=pair();return a.(int)*10+b}`, 46},
		{"nested", `func f()(n int){defer func(){n+=3}();for i:=range seq{
			for j:=range seq{if i+j==2{defer func(){n*=2}();return j+4}}
		};return 99}`, 15},
		{"bare", `func f()(n int){for i:=range seq{n+=i;if i==2{return}};return 99}`, 3},
		{"order", `func f()(n int){
			yield:=func(y func(int)bool){defer func(){n=n*10+2}();y(1)}
			defer func(){n=n*10+4}()
			for v:=range yield{defer func(){n=n*10+3}();return v}
			return 0
		}`, 1234},
		{"frozen", `type V struct{n int}
		func h()V{v:=V{4};yield:=func(y func()bool){y();v.n=9}
		for range yield{return v};return V{}}
		func f()int{return h().n}`, 4},
		{"panicAfter", `func after(y func()bool){y();panic("after")}
		func f()int{defer func(){recover()}();for range after{return 7};return 0}`, 7},
		{"closure", `func f()int{return func()int{for i:=range seq{return i+7};return 9}()}`, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, seq+tc.src, nil)
			for _, budget := range []int{1, 7, 1000} {
				f := ixgotest.Func(t, p, "f")
				f.Budget = budget
				v, err := f.Call()
				for i := 0; err == x.ErrBudget && i < 500; i++ {
					v, err = f.Resume()
				}
				if err != nil || v.Int() != tc.want {
					t.Fatalf("budget %d: %v %v", budget, v.Interface(), err)
				}
			}
		})
	}
}
