package language_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScriptViews(t *testing.T) {
	ixgotest.CheckRun(t, ixgotest.Compile(t, `
	import "unsafe"
	func run() bool {
		a:=[]byte("abcd")
		q:=unsafe.SliceData(a)
		b:=unsafe.Slice(q,2)
		if cap(b)!=2 || q!=&a[0]{return false}
		b[0]='x'
		p:=(*byte)(unsafe.Add(unsafe.Pointer(q),1))
		if *p!='b' || p!=&a[1] || a[0]!='x'{return false}
		text:=unsafe.String(p,2)
		if text!="bc" || unsafe.StringData(text)!=p{return false}
		x:=4
		key:=map[any]int{&x:5}
		z:=unsafe.Slice(&x,1)
		z[0]++
		if x!=5 || key[&x]!=x || &x!=unsafe.SliceData(z){return false}
		x=7
		if z[0]!=7{return false}
		v:=make([]int,0,2)
		r:=unsafe.SliceData(v)
		unsafe.Slice(r,2)[1]=42
		if v[:2][1]!=42{return false}
		var n []int
		if unsafe.SliceData(n)!=nil || unsafe.Slice((*int)(nil),0)!=nil{return false}
		empty:=unsafe.SliceData([]byte{})
		if empty==nil||(*byte)(unsafe.Pointer(empty))!=empty || unsafe.Slice(empty,0)==nil{return false}
		box:=[4]byte{3,4,5,6}
		view:=unsafe.Slice(&box[2],2)
		box=[4]byte{4,5,6,7}
		return view[0]==6 && &box[0]==unsafe.SliceData(box[:])
	}
	`, nil))
}

func TestViewBoundaries(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "unsafe"
	func short(){v:=[]byte{1,2};_=unsafe.String(&v[1],2)}
	func long(){p:=new(int);_=unsafe.Slice(p,2)}
	func empty(){_=*unsafe.SliceData([]int{})}
	func literal()string{v:=[]byte("abc");return unsafe.String(&v[0],3)}
	func external(text string){_=unsafe.StringData(text)}
	func raw(v []byte){*unsafe.SliceData(v)=9}
	func borrow(v []byte){_=unsafe.String(&v[0],1)}
	func replace(v []byte){a:=[]byte{1};a=v;*unsafe.SliceData(a)=9}
	func indir(v []byte){a:=[]byte{1};p:=&a;*p=v;*unsafe.SliceData(a)=9}
	`, nil)
	checkViewBoundaries(t, p)
	checkViewBoundaries(t, ixgotest.RoundTrip(t, p))
}

func checkViewBoundaries(t *testing.T, p *x.Program) {
	t.Helper()
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	host := []byte{7}
	for _, name := range strings.Fields("short long empty external raw borrow replace indir") {
		var args []x.Value
		switch name {
		case "short", "long", "empty":
		case "external":
			args = []x.Value{ixgotest.Invoke(t, a, "literal")}
		default:
			args = []x.Value{x.Bytes(host)}
		}
		var fault *x.PanicError
		if _, err := ixgotest.Bind(t, b, name).Call(args...); !errors.As(err, &fault) {
			t.Fatalf("%s accepted unproven storage: %v", name, err)
		}
	}
	if host[0] != 7 {
		t.Fatal("modified host memory")
	}
}
