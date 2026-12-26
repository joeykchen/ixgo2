package host_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostSpecRegisters(t *testing.T) {
	var calls int
	mixed := x.HostSpec{GoFunc: (func(uint64, any, complex64, ...float32) (uint64, string, complex64, error))(nil), Invoke: func(f x.CallFrame) {
		calls++
		if s := f.Site(); s.ArgCount != 4 || s.ResCount != 4 || !s.Variadic {
			panic("wrong call site")
		}
		n := uint64(f.Int(0))
		label := f.Any(1)
		z := complex64(f.Complex128(2))
		a := x.HostSlice[float32](f, 3)
		var err error
		if len(a) > 0 {
			a[0]++
			z += complex(a[0], 0)
		} else if a == nil {
			err = errors.New("nil")
		}
		f.SetInt(0, int(n+1))
		f.SetString(1, fmt.Sprintf("%T:%v", label, label))
		f.SetComplex128(2, complex128(z))
		f.SetError(3, err)
	}}
	h := x.Bindings{
		"mix": mixed,
		"two": x.HostSpec{GoFunc: (func(int, any) bool)(nil), Effect: x.EffectPure, Invoke: func(f x.CallFrame) {
			f.SetBool(0, f.Site().Effect == x.EffectPure && f.Int(0) == 3 && f.Any(1) == true)
		}},
		"mapBack": x.HostSpec{GoFunc: (func(map[string]int) map[string]int)(nil), Invoke: func(f x.CallFrame) {
			x.SetHostMap(f, 0, x.HostMap[string, int](f, 0))
		}},
	}
	p := ixgotest.Compile(t, `
 func tuple()(uint64,int,complex64,float32){return 41,1,2i,2}
 func run()bool{
  n,s,z,e:=mix(tuple())
  if n!=42 || s!="int:1" || z!=3+2i || e!=nil {return false}
  xs:=[]float32{3}
  f:=mix
  n,s,z,e=f(1<<63,"ok",0,xs...)
  if n!=1<<63+1 || s!="string:ok" || z!=4 || xs[0]!=4 || e!=nil {return false}
  _,_,_,e=mix(0,nil,0)
  if e==nil || e.Error()!="nil" || !two(3,true) {return false}
  defer mix(1,1,0)
  a:=map[string]int{"n":1}
  b:=mapBack(a)
  b["n"]++
  return a["n"]==2 && mapBack(nil)==nil
 }`, h)
	image := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(image, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		if !ixgotest.Run(t, prog, "run").Bool() {
			t.Fatal("wrong arguments or results", calls)
		}
	}
	if calls != 8 {
		t.Fatal(calls)
	}
}

func TestHostSpecZeroAlloc(t *testing.T) {
	sum := x.HostSpec{GoFunc: (func(int, int, int) int)(nil), Invoke: func(f x.CallFrame) {
		f.SetInt(0, f.Int(0)+f.Int(1)+f.Int(2))
	}}
	p := ixgotest.Compile(t, "func run()int{return sum(10,11,21)}", x.Bindings{"sum": sum})
	f := ixgotest.Func(t, p, "run")
	if got := testing.AllocsPerRun(50, func() {
		v, err := f.Call()
		if err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}); got != 0 {
		t.Errorf("got %v allocations", got)
	}
}

func TestDirectHostSpec(t *testing.T) {
	spec := x.HostSpec{GoFunc: func(a, b int) int { return a - b }, Direct: true, Effect: x.EffectReadOnly}
	h := x.Bindings{"op": spec}
	const src = "func run() int { return op(2, 40) }"
	p := ixgotest.Compile(t, src, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		plans := q.ExplainPlan()
		if !slices.ContainsFunc(plans, func(plan x.FunctionPlan) bool {
			return plan.Name == "run" && plan.Frame == "word"
		}) {
			t.Fatal(plans)
		}
		ixgotest.CheckScheduled(t, q, -38)
		if got := ixgotest.GoFunc(t, ixgotest.Func(t, q, "run")).(func() int)(); got != -38 {
			t.Fatal(got)
		}
	}

	// A custom adapter owns the implementation even when GoFunc is callable.
	spec.Invoke = func(f x.CallFrame) {
		if f.Site().Effect != x.EffectReadOnly {
			t.Fatal("lost host effect")
		}
		f.SetInt(0, f.Int(0)+f.Int(1))
	}
	h["op"] = spec
	ixgotest.CheckScheduled(t, ixgotest.Rebind(t, p, h), 42)
	ixgotest.CheckScheduled(t, ixgotest.Compile(t, src, h), 42)
}

func TestHostSpecRejectsInvalid(t *testing.T) {
	noop := func(x.CallFrame) {}
	withHost := func(any, x.CallFrame) {}
	for _, s := range []x.HostSpec{
		x.HostFuncWithContext[func()](nil),
		{GoFunc: func() {}, Invoke: noop, InvokeWithContext: withHost},
		{GoFunc: func() {}, Direct: true, InvokeWithContext: withHost},
		{GoFunc: func() {}, Effect: x.EffectPure, InvokeWithContext: withHost},
		{GoFunc: 1, Invoke: noop}, {GoFunc: func() {}}, {GoFunc: func() {}, Invoke: noop, Effect: 99},
		{GoFunc: 1, Direct: true}, {GoFunc: func(int32) int { return 0 }, Direct: true},
		{GoFunc: (func() int)(nil), Direct: true}, {GoFunc: func() {}, Direct: true, Async: true},
		{GoFunc: func(func()) {}, Direct: true}, {GoFunc: func(string) {}, Direct: true},
		{GoFunc: func() {}, Direct: true, Effect: 99},
		{GoFunc: func(*int) {}, Invoke: noop}, {GoFunc: func([]complex128) {}, Invoke: noop},
	} {
		if _, err := compiler.Compile("x.go", "package main", x.Bindings{"x": s}); err == nil {
			t.Fatalf("accepted %T", s.GoFunc)
		}
	}
}

func TestHostSpecCallbacks(t *testing.T) {
	var keep x.HostCallback
	h := x.Bindings{"on": x.HostSpec{
		GoFunc: (func(string, func(string, []uint16) (int, bool)) (int, string))(nil),
		Invoke: func(f x.CallFrame) {
			cb := f.Callback(1)
			if cb == nil {
				f.SetInt(0, -1)
				return
			}
			keep = cb
			out := cb(x.String(f.String(0)), x.SliceValue([]uint16{20, 21}))
			if !out[1].Bool() {
				panic("false callback")
			}
			f.SetInt(0, out[0].Int()+1)
			f.SetString(1, "ok")
		},
	}}
	p := ixgotest.Compile(t, `
 func run()int{
  if n,_:=on("",nil);n!=-1{return 0}
  x:=0
  n,s:=on("test",func(s string,a []uint16)(int,bool){
    for _,v:=range a{x+=int(v)}
    return x,s=="test"
  })
  if s!="ok"{return -1}
  return n
 }`, h)
	raw := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(raw, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		f := ixgotest.Func(t, prog, "run")
		f.Budget = 1
		val, err := f.Call()
		for i := 0; i < 500 && err == x.ErrBudget; i++ {
			val, err = f.Resume()
		}
		if err != nil || val.Int() != 42 {
			t.Fatal(err, val)
		}
		f.Release()
		out := keep(x.String("again"), x.SliceValue([]uint16{1}))
		if out[0].Int() != 42 || out[1].Bool() {
			t.Fatal(out)
		}
	}
	h["on"] = x.HostSpec{GoFunc: (func(string, func(string, []int) (int, bool)) (int, string))(nil), Invoke: func(x.CallFrame) {}}
	if _, err := (x.LoadOptions{}).LoadBytecode(raw, h); err == nil {
		t.Fatal("changed nested parameter")
	}
}
