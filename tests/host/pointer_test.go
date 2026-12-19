package host_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostScalarPointers(t *testing.T) {
	var a int
	var b int8
	var c int16
	var d int32
	var e int64
	var f uint
	var g uint8
	var h uint16
	var i uint32
	var j uint64
	var k uintptr
	var l float32
	var m float64
	var n complex64
	var o complex128
	var p bool
	var q string
	for _, arg := range []x.Value{x.Pointer(&a), x.Pointer(&b), x.Pointer(&c), x.Pointer(&d), x.Pointer(&e), x.Pointer(&f), x.Pointer(&g), x.Pointer(&h), x.Pointer(&i), x.Pointer(&j), x.Pointer(&k), x.Pointer(&l), x.Pointer(&m), x.Pointer(&n), x.Pointer(&o), x.Pointer(&p), x.Pointer(&q)} {
		typ := arg.Type()
		t.Run(typ, func(t *testing.T) {
			if fmt.Sprintf("%T", arg.Interface()) != typ {
				t.Fatal(arg)
			}
			op := "*p+=2"
			switch typ {
			case "*bool":
				op = "*p=!*p"
			case "*string":
				op = `*p+="ok"`
			case "*complex64", "*complex128":
				op = "*p+=2+3i"
			}
			src := fmt.Sprintf("func update(p %s) %s {%s;return *p}", typ, typ[1:], op)
			f := ixgotest.Func(t, ixgotest.Compile(t, src, nil), "update")
			for range 2 {
				before := reflect.ValueOf(arg.Interface()).Elem().Interface()
				got := ixgotest.Call(t, f, arg).Interface()
				if got == before || got != reflect.ValueOf(arg.Interface()).Elem().Interface() {
					t.Fatalf("%v -> %v, got %v", before, arg.Interface(), got)
				}
			}
		})
	}
}

func TestHostPointerIdentityAndLifetime(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
 type Num int
 type Index = int
 var saved *int
 func attach(p *Index, q *int, xs []int) bool {
   if p != q || &xs[0]!=p {return false}
   saved=p
   *q+=3
   pause()
   *p+=*q
   return *saved==xs[0]
 }
 func read()int{return *saved}
 func set(p *Num){}
 func nilp(p *int)bool{return p==nil}
 func callback()func(*int){return func(p *int){*p++}}
 `, x.Bindings{"pause": x.Yield{}}))
	xs := []int{2}
	p := x.Pointer(&xs[0])
	f := ixgotest.Bind(t, i, "attach")
	if _, err := f.Call(p, p, x.Ints(xs)); err != x.ErrYield || xs[0] != 5 {
		t.Fatalf("paused %v: %v", xs, err)
	}
	xs[0] = 11
	if v, err := f.Resume(); err != nil || !v.Bool() || xs[0] != 22 {
		t.Fatalf("resumed %v: %v", xs, err)
	}
	cb := ixgotest.Invoke(t, i, "callback").Func()
	ixgotest.Call(t, cb, p)
	if ixgotest.Invoke(t, i, "read").Int() != 23 {
		t.Fatal("saved pointer detached")
	}
	if _, err := i.Bind("set"); err == nil {
		t.Fatal("bound pointer to distinct script type")
	}
	nilp := ixgotest.Bind(t, i, "nilp")
	for _, wrong := range []x.Value{x.Pointer[float64](nil), x.Pointer(new(int64)), x.Int(0), x.Any(&xs[0])} {
		if _, err := nilp.Call(wrong); err == nil || !strings.Contains(err.Error(), "expected *int") {
			t.Fatalf("%s: %v", wrong.Type(), err)
		}
	}
	if !ixgotest.Call(t, nilp, x.Pointer[int](nil)).Bool() || ixgotest.Call(t, nilp, p).Bool() {
		t.Fatal("typed nil")
	}
}

func TestScalarElementPointers(t *testing.T) {
	for _, typ := range strings.Fields("int int8 int16 int32 int64 uint byte uint16 uint32 uint64 uintptr float32 float64") {
		t.Run(typ, func(t *testing.T) {
			src := strings.ReplaceAll(`func update() bool {
    a:=[]T{3}
    p:=&a[0]
    *p*=2
    a[0]++
    b:=[1]T{3}
    q:=&b[0]
    *q+=*p
    return *p==7 && a[0]==7 && b[0]==10 && p==&a[0] && q==&b[0]
   }`, "T", typ)
			if !ixgotest.Run(t, ixgotest.Compile(t, src, nil), "update").Bool() {
				t.Fatal("element write detached")
			}
		})
	}
}

func TestDeepPointerCall(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
 func walk(n int, dst *int) {
    if n==0 { *dst++; return }
    walk(n-1,dst)
 }
 `, nil))
	f := ixgotest.Bind(t, i, "walk")
	out := 0
	if _, err := f.Call(x.Int(1<<15), x.Pointer(&out)); err == nil || !strings.Contains(err.Error(), "script stack limit exceeded") || out != 0 {
		t.Fatalf("depth guard: out=%d err=%v", out, err)
	}
	f.Budget = 1
	_, err := f.Call(x.Int(4097), x.Pointer(&out))
	for n := 0; n < 200000 && err == x.ErrBudget; n++ {
		_, err = f.Resume()
	}
	if err != nil || out != 1 {
		t.Fatalf("deep call after fault: out=%d err=%v", out, err)
	}
}

func TestHostAnyPointer(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		type Alias = interface{}
		type Distinct interface{}
		type Method interface{ M() }
		func exchange(p *Alias, next any) any { old:=*p; *p=next; return old }
		func isNil(p *any) bool { return p==nil }
		func named(*Distinct){}
		func method(*Method){}
		func errptr(*error){}
	`, nil))
	var value any = "old"
	ptr := x.AnyPointer(&value)
	if ptr.Interface() != &value || ptr.Type() != "*interface {}" {
		t.Fatal(ptr)
	}
	f := ixgotest.Bind(t, i, "exchange")
	if got := ixgotest.Call(t, f, ptr, x.Any(12)).Interface(); got != "old" || value != 12 {
		t.Fatal(got, value)
	}
	if got := ixgotest.Call(t, f, ptr, x.Any(nil)).Interface(); got != 12 || value != nil {
		t.Fatal(got, value)
	}
	if got := ixgotest.Call(t, f, ptr, x.Any((*int)(nil))).Interface(); got != nil || value != (*int)(nil) {
		t.Fatal(got, value)
	}
	nilp := ixgotest.Bind(t, i, "isNil")
	if ixgotest.Call(t, nilp, ptr).Bool() || !ixgotest.Call(t, nilp, x.AnyPointer(nil)).Bool() {
		t.Fatal("typed nil")
	}
	for _, arg := range []x.Value{x.Any(&value), x.Pointer[int](nil)} {
		if _, err := nilp.Call(arg); err == nil {
			t.Fatal("accepted", arg)
		}
	}
	for _, name := range []string{"named", "method", "errptr"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatal("bound", name)
		}
	}
}

func TestInterfaceNilPointers(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
 import "reflect"
 type Index = int
 type Number int
 func values()[]any{ return []any{nil,(*Index)(nil),(*string)(nil),(*any)(nil)} }
 func round(v any)bool{
 p,ok:=v.(*int)
 return ok && p==nil && v!=nil && v==any((*int)(nil)) && reflect.ValueOf(v).IsNil()
 }
 func check()bool{
 xs:=values()
 n:=(*Number)(nil)
 if any(n)==xs[1]{return false}
 x,ok:=any(n).(*Number)
 if !ok||x!=nil||!round(xs[1]){return false}
 m:=map[any]int{nil:1,xs[1]:2,xs[2]:3,xs[3]:4}
 return m[nil]==1 && m[(*int)(nil)]==2 && m[(*string)(nil)]==3 && m[(*any)(nil)]==4
 }
 func typed()any{return (*int)(nil)}
 func escape()any{a:=1;return &a}
 `, nil))
	v := ixgotest.Invoke(t, i, "values").Anys()
	if !reflect.DeepEqual(v, []any{nil, (*int)(nil), (*string)(nil), (*any)(nil)}) {
		t.Fatal(v)
	}
	if !ixgotest.Invoke(t, i, "check").Bool() {
		t.Fatal("internal type check")
	}
	f := ixgotest.Bind(t, i, "round")
	for j, w := range v {
		if got := ixgotest.Call(t, f, x.Any(w)).Bool(); got != (j == 1) {
			t.Fatal(j, w, got)
		}
	}
	if ixgotest.Invoke(t, i, "typed").Interface() != (*int)(nil) {
		t.Fatal("typed nil result")
	}
	if ixgotest.Call(t, f, x.Any(new(int))).Bool() {
		t.Fatal("accepted a host address")
	}
	if _, e := ixgotest.Bind(t, i, "escape").Call(); e == nil {
		t.Fatal("returned a script address")
	}
}

func TestNilPointerPanicMessages(t *testing.T) {
	type named int
	type ptr *int
	for _, v := range []any{(*int)(nil), (*string)(nil), (*any)(nil), (*complex128)(nil)} {
		if got := (&x.PanicError{Value: v}).Message(); got != fmt.Sprintf("(%T) 0x0", v) {
			t.Errorf("%T: %q", v, got)
		}
	}
	for _, v := range []any{nil, ptr(nil), (*named)(nil), (*struct{})(nil), (*[]int)(nil), (**int)(nil), new(int)} {
		if got := (&x.PanicError{Value: v}).Message(); got != fmt.Sprint(v) {
			t.Errorf("%T: %q", v, got)
		}
	}
}
