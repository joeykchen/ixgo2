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
    import ("unsafe"; "reflect"; "fmt")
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
        data:=[]byte{1,2,3}
        tail:=data[1:]
        if unsafe.Pointer(&data[1])!=unsafe.Pointer(&tail[0]){return false}
        if fmt.Sprintf("%p",&tail[0])!=fmt.Sprintf("%#x",uintptr(unsafe.Pointer(&data[1]))){return false}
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
    func mismatch(){_=(*struct{ B float64 })(unsafe.Pointer(&struct{ A int }{42}))}
    func references(){_=(*struct{ B *int })(unsafe.Pointer(&struct{ A int }{42}))}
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
	for name, args := range map[string][]x.Value{"invalid": nil, "mismatch": nil, "references": nil, "foreign": {x.Ints(input)}} {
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
	for _, body := range []string{"func bad(n uintptr){_=unsafe.Pointer(n)}", "func bad(p unsafe.Pointer)unsafe.Pointer{n:=uintptr(p);return unsafe.Pointer(n)}"} {
		if _, err := compiler.Compile("invalid.go", "package main;import \"unsafe\";"+body, nil); err == nil {
			t.Fatal("accepted unsupported address conversion", body)
		}
	}
}

func TestOpaqueRecordLayout(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("fmt"; "unsafe")
	type Pair struct { A int; B int16 }
	type Renamed struct { X int; Y int16 }
	type Box struct { Inner Renamed }
	type Mask struct { _ struct { A, B int } }
	func cast(p unsafe.Pointer) *Box { return (*Box)(p) }
	func run() bool {
		var nilBox *Box
		if cast(unsafe.Pointer(nilBox)) != nil { return false }
		a := Pair{7, 9}
		u := unsafe.Add(unsafe.Pointer(&a), 0)
		b := cast(u)
		if fmt.Sprintf("%p",b) != fmt.Sprintf("%#x",uintptr(u)) { return false }
		if b != cast(u) || unsafe.Pointer(b) != u || &b.Inner != (*Renamed)(u) { return false }
		b.Inner.X++
		if a.A != 8 || b.Inner.Y != 9 { return false }
		*b = Box{Renamed{1, 2}}
		snapshot := *b
		a = Pair{11, 12}
		if snapshot.Inner.Y != 2 || b.Inner.X != 11 { return false }
		var outer struct{ box Box }
		box := &outer.box
		if fmt.Sprintf("%p",box) != fmt.Sprintf("%#x",uintptr(unsafe.Pointer(box))) { return false }
		if cast(unsafe.Pointer(box)) != box { return false }
		(*Pair)(unsafe.Pointer(box)).B = 14
		if box.Inner.Y != 14 { return false }
		x, y := struct{ A, B int }{1, 2}, struct{ X, Y int }{3, 4}
		return any(*(*Mask)(unsafe.Pointer(&x))) == any(*(*Mask)(unsafe.Pointer(&y)))
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
