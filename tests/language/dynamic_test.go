package language_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScriptInterfaceDispatch(t *testing.T) {
	p := ixgotest.Compile(t, `
	type I interface{ Add(int) int }
	type Read interface{ Get() int }
	type Both interface{ I; Read }
	type Counter struct{ n int }
	func(c *Counter) Add(n int)int{if c==nil{return -1}; c.n+=n;return c.n}
	func(c Counter) Get()int{c.n++;return c.n}
	type Inner struct{Counter}
	type Outer struct{Inner}
	type Wrap struct{I}
	func invoke(v I)int{defer v.Add(10);return v.Add(1)}
	func run()(int,int,int,int,int,int) {
		c:=Outer{Inner{Counter{3}}}
		var b Both=&c
		var r Read=b
		var w I=Wrap{b}
		f:=w.Add
		w=nil
		a:=invoke(b)
		d:=r.Get()
		expr:=I.Add; e:=expr(b,2)
		g:=f(3)
		var n *Counter
		var i I=n
		if i==nil || i.(*Counter)!=nil{panic("typed nil")}
		return a,d,e,g,c.n,i.Add(1)
	}
	func recursive(v I,n int)int {
		if n==0{return 0}
		return v.Add(1)+recursive(v,n-1)
	}
	func more()int{return recursive(&Counter{},20)}
	`, nil)
	for _, budget := range []int{1, 2, 7, 1000} {
		inst := ixgotest.New(t, p)
		for name, want := range map[string]any{"run": []any{4, 15, 16, 19, 19, -1}, "more": 210} {
			f := ixgotest.Bind(t, inst, name)
			f.Budget = budget
			v, err := f.Call()
			for n := 0; n < 3000 && errors.Is(err, x.ErrBudget); n++ {
				v, err = f.Resume()
			}
			if err != nil || !reflect.DeepEqual(v.Interface(), want) {
				t.Fatalf("%s budget %d: %v, %v", name, budget, v.Interface(), err)
			}
		}
	}
}

func TestScriptInterfaceTypes(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Count int
	type Action interface{ Apply(int) int }
	type Other interface{ Apply(Count) int }
	type V struct{N int}
	type S struct{ V; Slot any; P *int }
	func(s S) Apply(n int)int{s.N+=n;return s.N}
	type E string
	func(e E) Error()string{return string(e)}
	func run() bool {
		var nilAction Action
		if _,ok:=nilAction.(Action);ok{return false}
		var x int
		s:=S{V{3},Count(4),&x}
		var i Action=s
		s.N++
		if i.Apply(1)!=4 || i.Apply(1)!=4 || any(i)==s{return false}
		var v any=i
		if _,ok:=v.(Other);ok{return false}
		if _,ok:=v.(Action);!ok{return false}
		cp:=v.(S)
		if v!=cp{return false}
		cp.N++
		if v==cp{return false}
		z,ok:=any(4).(S)
		if ok || z.N!=0 || z.Slot!=nil || z.P!=nil{return false}
		var err error=E("ok")
		fn:=err.Error
		return fn()=="ok" && any(err).(error).Error()=="ok"
	}
	func fn()bool{
		var x any
		type CountFn func(int)int
		n:=0
		x=func(a int)int{n+=a;return n}
		if _,ok:=x.(CountFn);ok{return false}
		if _,ok:=x.(func(Count)int);ok{return false}
		f:=x.(func(int)int)
		if f(3)!=3|| x.(func(int)int)(1)!=4{return false}
		var g func()
		x=g
		return x!=nil && x.(func())==nil
	}
	func compare()bool{var x any=func(){};return x==x}
	func export()any{return Count(5)}
	func nilCall()(r bool){
		defer func(){r=recover()!=nil}()
		var i Action; i.Apply(3);return false
	}
	`, nil))
	for _, name := range []string{"run", "fn", "nilCall"} {
		if !ixgotest.Invoke(t, inst, name).Bool() {
			t.Fatal(name)
		}
	}
	for name, contains := range map[string]string{"compare": "uncomparable", "export": "script-only"} {
		if _, err := ixgotest.Bind(t, inst, name).Call(); err == nil || !strings.Contains(err.Error(), contains) {
			t.Fatal(name, err)
		}
	}
}

func TestScriptBoxOwnership(t *testing.T) {
	p := ixgotest.Compile(t, `
	func store(v []any){n:=0;v[0]=func()int{n++;return n}}
	func invoke(v []any)int{f,ok:=v[0].(func()int);if !ok{return -1};return f()}
	`, nil)
	i, j := ixgotest.New(t, p), ixgotest.New(t, p)
	args := x.Anys(make([]any, 1))
	ixgotest.Invoke(t, i, "store", args)
	for _, tc := range []struct {
		in   *x.Instance
		want int
	}{{i, 1}, {j, -1}, {i, 2}} {
		if got := ixgotest.Invoke(t, tc.in, "invoke", args).Int(); got != tc.want {
			t.Fatal(got)
		}
	}
}

func TestScriptInterfaceCancellation(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Task interface {Step()int}
	type N int
	func (n N) Step()int {pause();return int(n)+1}
	func run()int {var v Task=N(3); return v.Step()}
	`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Func(t, p, "run")
	for round := range 2 {
		if _, err := f.Call(); !errors.Is(err, x.ErrYield) {
			t.Fatal(err)
		}
		if round == 0 {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		} else if got, err := f.Resume(); err != nil || got.Int() != 4 {
			t.Fatal(got, err)
		}
	}
}
