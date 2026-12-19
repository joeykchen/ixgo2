package language_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestOpaquePointer(t *testing.T) {
	p := ixgotest.Compile(t, `
    import ("unsafe"; "reflect")
    type Record struct { A int; B int }
    type Same Record
    type Handle unsafe.Pointer
    type Wrapper struct { V Record }
    var zero unsafe.Pointer
    func hold(v int)unsafe.Pointer {return unsafe.Pointer(&v)}
    func run()bool{
        var empty *Record
        if zero!=nil || unsafe.Pointer(empty)!=nil || (*int)(zero)!=nil || any(zero)==nil || unsafe.Pointer(nil)!=zero{return false}
        a,b:=Record{7,8},Record{7,8}
        addr:=unsafe.Pointer(&a)
        if addr==unsafe.Pointer(&b) || (*Record)(addr)!=&a || any(addr)==any(&a){return false}
        (*Same)(addr).B=9
        if a.B!=9||b.B!=8{return false}
        m:=map[any]int{addr:2,Handle(addr):3}
        if m[unsafe.Pointer(&a)]!=2||m[Handle(addr)]!=3{return false}
        if _,ok:=any(addr).(Handle);ok{return false}
        box:=Wrapper{a}
        p:=unsafe.Pointer(&box.V.B)
        box=Wrapper{b}
        *(*int)(p)=42
        if box.V.B!=42||p!=unsafe.Pointer(&box.V.B){return false}
        if reflect.TypeOf(addr).String()!="unsafe.Pointer" || reflect.TypeOf(addr).Name()!="Pointer"{return false}
        q:=hold(11)
        return *(*int)(any(q).(unsafe.Pointer))==11
    }
    `, nil)
	ixgotest.CheckRun(t, p)
}

func TestOpaquePointerBounds(t *testing.T) {
	p := ixgotest.Compile(t, `
    import "unsafe"
    var x int
    var p=unsafe.Pointer(&x)
    func hidden()unsafe.Pointer{return p}
    func boxed()any{return p}
    func invalid(){*(*string)(p)="bad"}
    func foreign(input []int){*(*int)(unsafe.Pointer(&input[0]))=42}
    func carrier() chan any{q:=make(chan any,1);q<-p;return q}
    func owned(q chan any)bool{_,ok:=(<-q).(unsafe.Pointer);return ok}
    `, nil)
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	if _, ok := a.Global("p"); ok {
		t.Fatal("exposed private global")
	}
	if _, err := a.Bind("hidden"); err == nil {
		t.Fatal("bound private pointer signature")
	}
	if _, err := ixgotest.Bind(t, a, "boxed").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatal("exported pointer", err)
	}
	input := []int{7}
	for name, args := range map[string][]x.Value{"invalid": nil, "foreign": {x.Ints(input)}} {
		var fault *x.PanicError
		if _, err := ixgotest.Bind(t, a, name).Call(args...); !errors.As(err, &fault) || !strings.Contains(err.Error(), "unsafe.Pointer") {
			t.Fatal(name, err)
		}
	}
	if input[0] != 7 {
		t.Fatal("modified host slice")
	}
	transfer := ixgotest.Bind(t, a, "carrier")
	if !ixgotest.Invoke(t, a, "owned", ixgotest.Call(t, transfer)).Bool() || ixgotest.Invoke(t, b, "owned", ixgotest.Call(t, transfer)).Bool() {
		t.Fatal("pointer crossed instance boundary")
	}
	for _, body := range []string{"func bad(n uintptr){_=unsafe.Pointer(n)}", "func bad(p unsafe.Pointer)uintptr{return uintptr(p)}"} {
		if _, err := compiler.Compile("invalid.go", "package main;import \"unsafe\";"+body, nil); err == nil {
			t.Fatal("accepted unsupported address conversion", body)
		}
	}
}
