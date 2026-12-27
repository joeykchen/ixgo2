package language_test

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScriptPointers(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"escape", `
   func address(n int)*int { p:=n;return &p }
   func grow(n int,p *int){ if n==0 { *p += 4;return };grow(n-1,p) }
   func run()int{ a,b:=address(5),address(9);grow(48,a);if a==b{return -1}; return *a+*b }
  `, 18},
		{"new", `
   func apply(p *float64){*p*=1.5}
   func run()int{p:=new(float64);*p=4;apply(p);q:=new(*p);*q++;return int(*p*10+*q)}
  `, 67},
		{"identity", `
   var g int
   func run()int{
    x:=1
    p:=&x
    if p!=&x || &*p!=p || &g==p || &g!=&g || p==nil || nil==p {return -1}
    pp:=&p
    **pp=2
    p,*p=&g,3
    **pp=7
    return x*10+g
   }
  `, 37},
		{"field", `
   type S struct{X,Y int}
   func field(s *S)*int{return &s.X}
   func run()int{ s:=S{1,2};p:=field(&s); q:=&s.Y; s=S{3,4}
    if p!=&s.X||p==q{return -1}
    *p+=2
    return s.X*10+*q
   }
  `, 54},
		{"fieldThenRecord", `
   type S struct{X int}
   func update(x *int, before S)int{*x=9;return before.X*10+*x}
   func apply(p *S)int{return update(&p.X,*p)}
   func run()int{return apply(&S{4})}
  `, 49},
		{"receiver", `
   type S struct{n int}
   func(s *S) handle()func()int{return func()int{s.n++;return s.n}}
   func keep()func()int{s:=S{3};return s.handle()}
   func run()int{f:=keep();return f()*10+f()}
  `, 45},
		{"linked", `
   type Node struct{Val int;Next *Node}
   func(p *Node) sum()int{if p==nil{return 0};return p.Val+p.Next.sum()}
   func run()int{p:=new(Node);p.Val=7;p.Next=&Node{Val:8};return p.sum()}
  `, 15},
		{"closure", `
   func keep()(func()int,*int){ x:=1;p:=&x;return func()int{x++;return *p},p }
   func run()int{f,p:=keep();*p=4;return f()*10+*p}
  `, 55},
		{"loops", `
   func run()int{
    var first,last *int
    for i:=0;i<3;i++ {if i==0{first=&i};last=&i}
    if first==last{return -1}
    *first=4
    return *first*10+*last
   }
  `, 42},
		{"containers", `
   type Vec [2]int
   type List []int
   func (v *Vec) bump(){v[0]++;(*v)[1]++}
   func (l *List) push(){*l=append(*l,4)}
   func run()int{
    var v Vec
    v.bump()
    p:=&v
    for i,n:=range p{if i==0{p[1]+=n}}
    var l List
    l.push()
    return p[0]+10*v[1]+l[0]
   }
  `, 25},
		{"nilArray", `
   func run()int{
    var p *[3]int
    n:=0
    for i:=range *p{n+=i}
    for range p{n++}
    return n
   }
  `, 6},
		{"nil", `
   type S struct{X int}
   func (s *S) nilSafe()int{if s==nil{return 1};return 0}
   func fail(f func())(n int){defer func(){if recover()!=nil{n=1}}();f();return}
   func run()int{
    var p *int
    var s *S
    var a *[1]int
    if p!=nil || s!=nil {return -1}
    calls:=0
    ptr:=func()*int{calls++;return p}
    n:=fail(func(){_=&*ptr()})+fail(func(){_=&(*a)})
    if calls!=1{return -1}
    return n+s.nilSafe()+fail(func(){_=*p})+fail(func(){*p=1})+fail(func(){_= &s.X})
   }
  `, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ixgotest.CheckRoundTrip(t, ixgotest.Compile(t, tc.src, nil), tc.want)
		})
	}
}

func TestExplicitPointerReceiver(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"call", "return (*p).read()", -1},
		{"value", "_ = (*p).read; return 0", -1},
		{"defer", "defer (*p).read(); return 0", -1},
		{"pointer", "return p.read()", 1},
		{"pointerToPointer", "q := &p; return (*q).read()", 1},
		{"promoted", "q := &Outer{p}; return (*q).read()", 1},
		{"snapshot", "p = &S{2}; f := (*p).read; p = nil; return f()", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `
				type S struct{ n int }
				type Outer struct{ *S }
				func (s *S) read() int { if s == nil { return 1 }; return s.n }
				func run() (n int) {
					defer func(){ if recover() != nil { n = -1 } }()
					var p *S
					`+tc.body+`
				}`, nil)
			ixgotest.CheckRoundTrip(t, p, tc.want)
		})
	}
}

func TestAddressOfNilPointer(t *testing.T) {
	p := ixgotest.Compile(t, `
		func run() (v any) {
			defer func() { v = recover() }()
			var p *int
			_ = &*p
			return
		}`, nil)
	v := ixgotest.Run(t, p, "run").Interface()
	if err, ok := v.(runtime.Error); !ok || err.Error() != "runtime error: invalid memory address or nil pointer dereference" {
		t.Fatalf("recovered %T: %v", v, v)
	}
}

func TestPointerBoundary(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
  var p *int
  func ptr()*int{return p}
  func set(x **int){p=*x}
  func expose()func()*int{return ptr}
  func save(){n:=7;p=&n;pause();n=11}
  func read()int{return *p}
 `, x.Bindings{"pause": x.Yield{}}))
	if _, ok := i.Global("p"); ok {
		t.Fatal("exposed global pointer")
	}
	if err := i.SetGlobal("p", x.Int(0)); err == nil {
		t.Fatal("assigned pointer from host")
	}
	for _, name := range []string{"ptr", "set"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatalf("bound %s", name)
		}
	}
	if _, err := ixgotest.Bind(t, i, "expose").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatalf("returned unsafe function: %v", err)
	}
	save := ixgotest.Bind(t, i, "save")
	if _, err := save.Call(); !errors.Is(err, x.ErrYield) {
		t.Fatal(err)
	}
	if err := save.Cancel(); err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Invoke(t, i, "read").Int(); got != 7 {
		t.Fatalf("cancel cleared escaped cell: %d", got)
	}
}

// Reuse the same recursive code for a plain cell, a field whose owner
// changes and two kinds of storage already shared with a slice.
func TestRecursivePointerStorage(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "unsafe"
 type Cell struct{ Value int; A [1]int }
 type Outer struct{ Pad int; C Cell }
 func add(n int,p *int){
    if n<2{ *p+=n; return }
    add(n-1,p); add(n-2,p)
 }
 func run()bool{
    direct:=new(int)
    *direct=3
    add(5,direct)
    box:=Outer{Pad:13}
    c:=&box.C
    field,view:=&c.Value,c.A[:]
    *c=Cell{4,[1]int{9}}
    add(5,field)
    c.Value++
    old:=c.A
    c.A=[1]int{17}
    add(5,&view[0])
    n:=4
    shared:=unsafe.Slice(&n,1)
    add(5,&n)
    return *direct==8 && box.Pad==13 && box.C.Value==10 &&
      old[0]==9 && box.C.A[0]==22 && shared[0]==9
 }
 `, nil)
	ixgotest.CheckRun(t, p)
	ixgotest.CheckRun(t, ixgotest.RoundTrip(t, p))
}
