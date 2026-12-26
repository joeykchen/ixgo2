package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestWeak(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"basic", `func run()bool{x:=1;p:=weak.Make(&x);return p.Value()==&x}`},
		{"nil", `func run()bool{var p weak.Pointer[int];return p==weak.Make[int](nil)&&p.Value()==nil && weak.Make((*int)(nil)).Value()==nil}`},
		{"identity", `func run()bool{x,y:=42,42;a,b:=weak.Make(&x),weak.Make(&y);m:=map[weak.Pointer[int]]int{a:7};*a.Value()=17;return a!=b&&x==17&&m[weak.Make(&x)]==7&&m[b]==0&&b.Value()==&y}`},
		{"global", `var x int;var p=weak.Make(&x);func run()bool{x=42;return *p.Value()==42&&p==weak.Make(&x)}`},
		{"fields", `type Pair struct{X,Y int};type Outer struct{A,B Pair}
	func run()bool{x:=Outer{};p,q:=weak.Make(&x.A.X),weak.Make(&x.B.X);x=Outer{Pair{41,3},Pair{8,2}};*p.Value()++;return p!=q&&q.Value()==&x.B.X&&x.A.X==42&&p==weak.Make(&x.A.X)}`},
		{"element", `func run()bool{s:=[]int{3,4};p:=weak.Make(&s[0]);*p.Value()=8;return p!=weak.Make(&s[1])&&s[0]==8&&p==weak.Make(&s[0])}`},
		{"empty", `func run()bool{s:=make([]int,0);p:=weak.Make((*[0]int)(s));return p.Value()!=nil&&p.Value()==(*[0]int)(s)}`},
		{"empty-tail", `import "runtime"
	func run()bool{a:=make([]int,4);p:=(*[0]int)(a[4:]);w:=weak.Make(p);runtime.GC();return w.Value()==p&&weak.Make(p)==w}`},
		{"zero-width", `func run()bool{a:=make([]struct{},2);p:=(*[2]struct{})(a);return weak.Make(p).Value()==p}`},
		{"scalar-view", `import "unsafe"
	func run()bool{x:=42;s:=unsafe.Slice(&x,1);p,q:=weak.Make(&x),weak.Make(unsafe.SliceData(s));return p.Value()==q.Value()&&p==q&&*p.Value()==x}`},
		{"record-view", `import ("unsafe"; "runtime")
	type Pair struct{ X, Y int }; type Box struct{ P Pair }
	func run()bool{
		a:=Pair{1,2}
		p:=(*Box)(unsafe.Pointer(&a))
		w:=weak.Make(p)
		w.Value().P.X++
		ok:=w.Value()==p && a.X==2 && w==weak.Make(p)
		runtime.KeepAlive(p)
		return ok
	}`},
		{"drop", `import "runtime"
	func run()bool{p:=new(int);w:=weak.Make(p);p=nil;runtime.GC();return w.Value()==nil}`},
		{"slice-array", `func run()bool{s:=[]int{3,4};p:=weak.Make((*[2]int)(s));p.Value()[1]=8;return p==weak.Make((*[2]int)(s))&&s[1]==8&&p.Value()==(*[2]int)(s)}`},
		{"array", `func run()bool{a:=[2]byte{4,7};p:=weak.Make(&a);p.Value()[0]=8;return a[0]==8&&p==weak.Make((*[2]byte)(a[:]))&&p.Value()==&a}`},
		{"record-array", `type S struct{N int};func run()bool{a:=[2]S{{4},{7}};p:=weak.Make(&a);p.Value()[0].N=8;return a[0].N==8&&p==weak.Make((*[2]S)(a[:]))&&p.Value()==&a}`},
		{"self", `type Node struct{ Next weak.Pointer[Node]; V int };func run()bool{p:=new(Node);p.Next=weak.Make(p);p.Next.Value().V=7;return p.V==7&&p.Next.Value()==p}`},
		{"non-comparable", `func run()bool{s:=[]int{4};p:=weak.Make(&s);(*p.Value())[0]=7;return p==weak.Make(&s)&&s[0]==7}`},
		{"generic", `func get[T any](x *T)func()*T{p:=weak.Make(x);return p.Value};func run()bool{n:=42;s:="x";return get(&n)()==&n&&get(&s)()==&s}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "weak";`+tc.body, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

func TestWeakLifetime(t *testing.T) {
	p := ixgotest.Compile(t, `
	import("weak";"runtime")
	type Item struct{ V int }
	var a,b weak.Pointer[Item]
	var field weak.Pointer[int]
	var signal=make(chan *Item,1)
	func setup(){
		p:=&Item{42}
		a,b,field=weak.Make(p),weak.Make(p),weak.Make(&p.V)
		runtime.SetFinalizer(p,func(x *Item){signal<-x})
		runtime.GC()
		if a.Value()!=p||field.Value()!=&p.V{panic("lost live object")}
	}
	func collect()int{
		runtime.GC()
		p:=<-signal
		if a.Value()!=nil||field.Value()!=nil||a!=b||a==weak.Make[Item](nil)||a==weak.Make(p){panic("stale weak identity")}
		return p.V
	}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "setup")
		checkFinalizerCall(t, ixgotest.Bind(t, i, "collect"), 1, 42)
	}
}

func TestWeakArrayFinalizer(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("runtime"; "weak")
	type block [128]byte
	var live []byte
	var ref weak.Pointer[block]
	var done = make(chan *block, 1)
	func obsolete(*block) { panic("obsolete finalizer") }
	func setup() {
		p := new(block)
		ref = weak.Make((*block)(p[:]))
		alias := ref.Value()
		runtime.SetFinalizer(p, obsolete)
		runtime.SetFinalizer(alias, nil)
		if weak.Make(p) != ref { panic("different weak pointers") }
		runtime.SetFinalizer(ref.Value(), obsolete)
		runtime.SetFinalizer(p, nil)
		live = p[1:]
	}
	func rearm() {
		runtime.GC()
		p := ref.Value()
		if p == nil { panic("lost live array") }
		runtime.SetFinalizer(p, func(q *block) { done <- q })
		live[0] = 42
		live = nil
	}
	func run() int {
		setup()
		rearm()
		runtime.GC()
		p := <-done
		if ref.Value() != nil || ref == weak.Make(p) { panic("stale weak pointer") }
		return int(p[1])
	}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		checkFinalizerCall(t, ixgotest.Func(t, prog, "run"), 1, 42)
	}
}

func TestWeakArrayOwnership(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("runtime"; "weak")
	type block [64]byte
	func rejected(p *block) (ok bool) {
		defer func(){ ok = recover() != nil }()
		runtime.SetFinalizer(weak.Make(p).Value(), nil)
		return
	}
	func run(host []byte) bool {
		p := new(block)
		w := weak.Make(p)
		runtime.SetFinalizer(w.Value(), func(*block){})
		runtime.SetFinalizer(p, nil)
		a := new([128]byte)
		weak.Make(a)
		ok := rejected((*block)(a[:])) && rejected((*block)(a[1:])) &&
			rejected((*block)(make([]byte, 64))) && rejected((*block)(host))
		runtime.KeepAlive(a)
		return ok
	}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		if !ixgotest.Call(t, ixgotest.Func(t, prog, "run"), x.Bytes(make([]byte, 64))).Bool() {
			t.Fatal("accepted finalizer on unowned storage")
		}
	}
}

// Converting a slice to an array pointer creates a transient VM wrapper.
// Only the backing store survives across these calls.
func TestWeakBacking(t *testing.T) {
	p := ixgotest.Compile(t, `
	import("weak";"runtime")
	var live []int
	var a weak.Pointer[[2]int]
	func setup(){
		live=[]int{8,9,10,11}
		a=weak.Make((*[2]int)(live[1:]))
	}
	func pin()bool{
		runtime.GC()
		p:=a.Value()
		if p==nil||p!=(*[2]int)(live[1:])||a!=weak.Make((*[2]int)(live[1:]))||a==weak.Make((*[2]int)(live)){return false}
		s:=p[:]
		s[1]=42
		return cap(s)==2&&len(s)==2&&live[2]==42&&live[0]==8&&live[3]==11
	}
	func release(){live=nil}
	func gone()bool{runtime.GC();return a.Value()==nil}
	`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "setup")
		if !ixgotest.Invoke(t, i, "pin").Bool() {
			t.Fatal("lost backing store or exposed wrong range")
		}
		ixgotest.Invoke(t, i, "release")
		if !ixgotest.Invoke(t, i, "gone").Bool() {
			t.Fatal("weak pointer kept backing store alive")
		}
	}
}

func TestWeakHost(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "weak"
	func run(p *complex64,q *int,a *any)bool{
		w,z,v:=weak.Make(p),weak.Make(q),weak.Make(a)
		if w.Value()!=p||z.Value()!=q||v.Value()!=a{return false}
		if p!=nil{*w.Value()=1+2i;*z.Value()++;*v.Value()="ok"}
		return true
	}
	`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, prog, "run")
		var n int
		var c complex64
		var a any
		if !ixgotest.Call(t, f, x.Pointer(&c), x.Pointer(&n), x.AnyPointer(&a)).Bool() || n != 1 || c != 1+2i || a != "ok" {
			t.Fatal(n, c, a)
		}
		if !ixgotest.Call(t, f, x.Pointer[complex64](nil), x.Pointer[int](nil), x.AnyPointer(nil)).Bool() {
			t.Fatal("typed nil")
		}
	}
}

func TestWeakRejected(t *testing.T) {
	for _, expr := range []string{`weak.Make(42)`, `weak.Make(new(int)).ref`, `weak.Pointer[int](weak.Make(new(uint)))`} {
		if _, err := compiler.Compile("main.go", `package main;import "weak";var _=`+expr, nil); err == nil {
			t.Error("accepted", expr)
		}
	}
}

// A successful send wakes the receiver, but only the receiver can drop
// its last reference. The collection must finish before Value runs.
func TestWeakAfterWake(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("runtime"; "weak")
	func run() bool {
		ch := make(chan int)
		p := new([64]byte)
		w := weak.Make(p)
		go func(){ <-ch; runtime.KeepAlive(p) }()
		runtime.Gosched()
		ch <- 1
		runtime.GC()
		return w.Value() == nil
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
