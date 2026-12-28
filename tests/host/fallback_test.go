//go:build !ixgo2_noreflect

package host_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const nativeMethods = true

func TestInterchangeableTableFactories(t *testing.T) {
	get := func() *Operators { return &Operators{Run: func(n int) int { return n + 1 }} }
	p := ixgotest.Compile(t, operators+"func run() int { return Get().Run(41) }", x.Bindings{"Get": get})
	for _, binding := range []any{x.BindTable(get), get} {
		p = ixgotest.Rebind(t, p, x.Bindings{"Get": binding})
		if got := ixgotest.Run(t, p, "run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

func TestReflectHostWindows(t *testing.T) {
	var saved map[string]int
	var trace []string
	bindings := x.Bindings{
		"pkg.Parse": func(n uint16, s string, u any, tail ...int64) (uint64, string, bool, error) {
			if len(tail) == 0 {
				return 0, "", tail == nil, errors.New("empty")
			}
			tail[0]++
			return uint64(n) + uint64(tail[0]), fmt.Sprintf("%s %T %v", s, u, u), false, nil
		},
		"pkg.Matrix": func(a [2]float32, z complex64, w complex128) ([2]float32, complex128) {
			a[1] += real(z)
			return a, w + complex128(z)
		},
		"pkg.Lookup": func(m map[string]int, n int) (map[string]int, bool) {
			if m == nil {
				return nil, false
			}
			m["n"] += n
			saved = m
			return m, true
		},
		"pkg.Wide": func(a, b, c, d, e, f, g, h int, tail ...int) int {
			return a + b + c + d + e + f + g + h + tail[0]
		},
		"pkg.Note": func(s string, v any) { trace = append(trace, fmt.Sprint(s, v)) },
		"pkg.Any":  func(a any, b any) (any, any) { return b, a },
	}
	p := ixgotest.Compile(t, `import "pkg"
 func pair()(string,int){return "ok",2}
 func mainTest()int{
  defer pkg.Note(pair())
  var xs=[]int64{1}
  parse:=pkg.Parse
  n,s,b,err:=parse(40,"x",true,xs...)
  if n!=42 || s!="x bool true" || b || err!=nil || xs[0]!=2{return 1}
  _,_,b,err=pkg.Parse(0,"",nil)
  if !b || err==nil || err.Error()!="empty" {return 2}
  x,y:=pkg.Any(7,nil)
  if x!=nil||y!=7{return 3}
  a:=[2]float32{1,2}
  v,z:=pkg.Matrix(a,2+3i,4i)
  if a[1]!=2||v[1]!=4||z!=2+7i{return 4}
  if m,ok:=pkg.Lookup(nil,0);m!=nil||ok{return 5}
  m:=map[string]int{"n":1}
  other,ok:=pkg.Lookup(m,3)
  other["n"]++
  if m["n"]!=5||!ok{return 6}
  if pkg.Wide(1,2,3,4,5,6,7,8,6)!=42{return 7}
  return 42
 }`, bindings)
	image := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(image, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		trace = nil
		if v := ixgotest.Run(t, prog, "mainTest"); v.Int() != 42 || saved["n"] != 5 || fmt.Sprint(trace) != "[ok2]" {
			t.Fatal(v.Int(), saved, trace)
		}
	}
}

func TestReflectHostRebind(t *testing.T) {
	p := ixgotest.Compile(t, `func f(a int8,b uint32,c float32) int16
 func run()int16{return f(-1,20,23)}`, x.Bindings{"f": func(a int8, b uint32, c float32) int16 { return 0 }})
	image := ixgotest.Marshal(t, p)
	h := x.Bindings{"f": func(a int8, b uint32, c float32) int16 { return int16(a) + int16(b) + int16(c) }}
	q, err := (x.LoadOptions{}).LoadBytecode(image, h)
	if err != nil {
		t.Fatal(err)
	}
	if v := ixgotest.Run(t, q, "run"); v.Int16() != 42 {
		t.Fatal(v)
	}
	h["f"] = func(a int8, b uint64, c float32) int16 { return 42 }
	if _, err := (x.LoadOptions{}).LoadBytecode(image, h); err == nil {
		t.Fatal("accepted changed input type")
	}
}

func TestReflectCallbackExchange(t *testing.T) {
	type cb = func(string, int, ...int) (int, string, error)
	var saved cb
	var closed int
	h := x.Bindings{
		"reduce": func(label string, f cb, values ...int) (string, int) {
			defer func() { closed++ }()
			if f == nil {
				return "nil", 0
			}
			saved = f
			n, s, err := f(label, 3, values...)
			if err != nil {
				return err.Error(), -1
			}
			return s, n + 1
		},
	}
	p := ixgotest.Compile(t, `
 var visits int
 func run()int{
    if s,v:=reduce("a",nil);s!="nil"||v!=0{return -1}
    x:=0
    f:=func(s string,n int, vals ...int)(int,string,error){
      for i:=0;i<n;i++ {visits++}
      for _,v:=range vals{x+=v}
      return x,s+"!",nil
    }
    s,n:=reduce("ok",f,20,21)
    if s!="ok!"||visits!=3{return -2}
    return n
 }`, h)
	raw := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(raw, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		closed = 0
		i := ixgotest.New(t, prog)
		f := ixgotest.Bind(t, i, "run")
		f.Budget = 1
		val, err := f.Call()
		seen := 0
		for n := 0; n < 500 && err == x.ErrBudget; n++ {
			visits, _ := i.Global("visits")
			if visits.Int() > seen+1 {
				t.Fatal("callback ran past budget")
			}
			seen = visits.Int()
			val, err = f.Resume()
		}
		if err != nil || val.Int() != 42 || closed != 2 || seen != 3 {
			t.Fatal(err, val, closed, seen)
		}
		if n, s, e := saved("again", 1, 1); e != nil || n != 42 || s != "again!" {
			t.Fatal(n, s, e)
		}
		if n, s, e := saved("nil", 1); e != nil || n != 42 || s != "nil!" {
			t.Fatal(n, s, e)
		}
	}
}

func TestReflectCallbackCancel(t *testing.T) {
	var calls, exits int
	p := ixgotest.Compile(t, `func run(){on(9,func(s string,payload any) {if s=="wait"&&payload==9 {for{}}})}`, x.Bindings{
		"on": func(n int, fn func(string, any)) { calls++; defer func() { exits++ }(); fn("wait", n) },
	})
	f := ixgotest.Func(t, p, "run")
	f.Budget = 100
	for i := 1; i <= 2; i++ {
		if _, err := f.Call(); err != x.ErrBudget || calls != i || exits != i-1 {
			t.Fatalf("not paused in callback: %v / %d / %d", err, calls, exits)
		}
		f.Cancel()
		if exits != i {
			t.Fatal("host still parked")
		}
	}
}

func TestReflectCallbackArguments(t *testing.T) {
	var check func() bool
	var pair func(string, any)
	var failure func() error
	h := x.Bindings{
		"capture": func(a func() bool, b func(string, any), c func() error) { check, pair, failure = a, b, c },
		"probe":   func(x uint32, fn func(uint32) uint32) (uint32, bool, error) { return fn(x), true, nil },
	}
	p := ixgotest.Compile(t, `import "errors"
 func run()int{
   n:=0
   capture(func()bool{return n==42},func(name string,value any){if name=="n"{n=value.(int)}},func()error{return errors.New("failed")})
   v,yes,e:=probe(21,func(v uint32)uint32{return 2*v})
   if !yes||e!=nil{return -1}
   return int(v)
 }`, h)
	if v := ixgotest.Run(t, p, "run"); v.Int() != 42 || check() {
		t.Fatal(v)
	}
	pair("n", 42)
	if !check() || failure().Error() != "failed" {
		t.Fatal("lost shared callback state")
	}
}
