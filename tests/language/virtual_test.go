package language_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestVirtualAddress(t *testing.T) {
	ixgotest.CheckRun(t, ixgotest.Compile(t, `
	import "unsafe"
	type Handle unsafe.Pointer
	func run()bool {
		var p unsafe.Pointer
		if unsafe.Pointer(uintptr(p))!=nil || unsafe.Add(p,0)!=nil{return false}
		x:=11
		u:=Handle(uintptr(unsafe.Pointer(&x)))
		if *(*int)(u)!=11 || Handle(&x)!=u{return false}
		a:=[4]int{1,2,3,4}
		const width=unsafe.Sizeof(a[0])
		p=unsafe.Pointer(&a)
		hits:=0
		base:=func()unsafe.Pointer{hits++;return p}
		delta:=func()uintptr{p=nil;hits++;return 2*width}
		ptr:=unsafe.Pointer(uintptr(base()) + delta())
		q:=(*int)(ptr)
		if hits!=2 || p!=nil || q!=&a[2] || unsafe.Pointer(q)!=ptr{return false}
		m:=map[any]int{ptr:3,unsafe.Pointer(&a):4}
		v:=a[:]
		a=[4]int{11,22,33,44}
		*q+=7
		origin:=unsafe.Pointer(uintptr(ptr)-2*width)
		if *q!=40 || v[2]!=40 || m[origin]!=4 || m[unsafe.Add(origin,2*width)]!=3{return false}
		if (*[4]int)(origin)!=&a || (*int)(origin)!=&a[0]{return false}
		b:=[3]byte{'a','b','c'}
		back:=unsafe.Add(unsafe.Add(unsafe.Pointer(&b),2),-1)
		*(*byte)(back)='d'
		return b[1]=='d'
	}`, nil))
}

func TestVirtualAddressLimits(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "unsafe"
	var a [2]int
	var addr=unsafe.Pointer(&a)
	const width=unsafe.Sizeof(a[0])
	func end(){_=unsafe.Pointer(uintptr(addr)+2*width)}
	func before(){_=unsafe.Pointer(uintptr(addr)-width)}
	func huge(){n:=^uintptr(0)-width+1;_=unsafe.Add(addr,n)}
	func misaligned(){_=unsafe.Add(addr,1)}
	func shifted(){_=(*[2]int)(unsafe.Add(addr,width))}
	func wrong(){_=(*string)(unsafe.Add(addr,width))}
	func scalar(){_=unsafe.Add(unsafe.Pointer(new(int)),width)}
	func empty(){_=(*int)(unsafe.Pointer(new([0]int)))}
	func nilBase(){_=unsafe.Add(nil,1)}
	func foreign(input []int){*(*int)(unsafe.Pointer((*[2]int)(input)))=99}
	`, nil)
	i := ixgotest.New(t, p)
	input := []int{1, 2}
	for _, name := range strings.Fields("end before huge misaligned shifted wrong scalar empty nilBase foreign") {
		var args []x.Value
		if name == "foreign" {
			args = []x.Value{x.Ints(input)}
		}
		var fault *x.PanicError
		if _, err := ixgotest.Bind(t, i, name).Call(args...); !errors.As(err, &fault) || !strings.Contains(err.Error(), "unsafe.Pointer") {
			t.Fatal(name, err)
		}
	}
	if input[0] != 1 {
		t.Fatal("wrote through a borrowed slice")
	}
	for _, expr := range []string{"uintptr(7)", "n+1", "extract(addr)", "n+uintptr(addr)"} {
		src := "package main;import \"unsafe\";func extract(unsafe.Pointer)uintptr{return 9};func f(addr unsafe.Pointer,n uintptr){_=unsafe.Pointer(" + expr + ")}"
		if _, err := compiler.Compile("invalid.go", src, nil); err == nil {
			t.Fatal("accepted fabricated address", expr)
		}
	}
}
