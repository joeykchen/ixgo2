package image_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageVirtualAddress(t *testing.T) {
	p := ixgotest.Compile(t, `
    import "unsafe"
    var a=[3]int{1,2,3}
    var base=unsafe.Pointer(&a)
    const size=unsafe.Sizeof(a[0])
    func invalid(){_=(*string)(base)}
    func past(){_=unsafe.Pointer(uintptr(base)+3*size)}
    func before(){_=unsafe.Pointer(uintptr(base)-size)}
    func run()bool{
        var empty *int
        if (*int)(unsafe.Pointer(empty))!=nil{return false}
        const zero uintptr=0
        if unsafe.Pointer(zero)!=nil || uintptr(unsafe.Pointer(empty))!=0{return false}
        if uintptr(base)==0 || uintptr(base)!=uintptr(unsafe.Pointer(&a)){return false}
        p:=unsafe.Pointer(uintptr(base)+2*size)
        q:=unsafe.Pointer(uintptr(p)-size)
        if uintptr(p)==uintptr(q) || uintptr(p)!=uintptr(unsafe.Pointer(&a[2])){return false}
        *(*int)(q)=42
        return a[1]==42 && *(*int)(p)==3 && (*[3]int)(base)==&a
    }
    `, nil)
	ixgotest.CheckRun(t, p)
	q := ixgotest.RoundTrip(t, ixgotest.RoundTrip(t, p))
	ixgotest.CheckRun(t, q)
	i := ixgotest.New(t, q)
	for _, name := range []string{"invalid", "past", "before"} {
		var fault *x.PanicError
		if _, err := ixgotest.Bind(t, i, name).Call(); !errors.As(err, &fault) {
			t.Fatal(name, err)
		}
	}
}
