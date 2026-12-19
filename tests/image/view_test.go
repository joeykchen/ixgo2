package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageScriptViews(t *testing.T) {
	p := ixgotest.Compile(t, `
    import "unsafe"
    func run()bool{
        a:=[]byte("abcd")
        q:=unsafe.SliceData(a)
        *q='x'
        p:=(*byte)(unsafe.Add(unsafe.Pointer(q),1))
        *p='y'
        text:=unsafe.String(p,2)
        if text!="yc" || unsafe.StringData(text)!=p || unsafe.String(unsafe.StringData("ok"),2)!="ok"{return false}
        if unsafe.SliceData([]int(nil))!=nil || unsafe.Slice((*byte)(nil),0)!=nil{return false}
        u:=uint64(3)
        unsafe.Slice(&u,1)[0]+=2
        if u!=5{return false}
        x:=4
        s:=unsafe.Slice(&x,1)
        s[0]=42
        v:=make([]int,0,2)
        r:=unsafe.SliceData(v)
        unsafe.Slice(r,2)[1]=x
        return v[:2][1]==42 && x==42 && a[0]=='x' && p==&a[1]
    }
    `, nil)
	ixgotest.CheckRun(t, ixgotest.RoundTrip(t, ixgotest.RoundTrip(t, p)))
}
