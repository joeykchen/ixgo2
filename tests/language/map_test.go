package language_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScalarMaps(t *testing.T) {
	for _, tt := range []struct {
		name, src string
		want      any
	}{
		{"literal", `func f() int { n:=41; m:=map[string]int{"key":n}; m["key"]++; return m["key"] }`, 42},
		{"make", `func f() bool {m:=make(map[bool]string,2);a:=m;m[true]+="ok";m[false]="b";delete(a,false);return len(a)==1 && a[true]=="ok" && a[false]==""}`, true},
		{"nil", `func f() bool {var a map[int]int; delete(a,0); return a==nil && nil==a && len(a)==0 && a[0]==0 && make(map[int]int)!=nil}`, true},
		{"float", `func f() float64 {m:=map[float64]float64{0:2}; z:=0.0; m[-z]*=21; m[z/z]=3;return m[0]+m[z/z]}`, 42.0},
		{"ok", `func f() bool {m:=map[int]bool{1:false};v,ok:=m[1];delete(m,1);_,after:=m[1];return !v && ok && !after}`, true},
		{"globals", `var m=map[string]int{"":4};var a,b=m[""];func f() bool { var k string;v,ok:=m[k];return a==4 && b && v==4 && ok }`, true},
		{"swap", `func f() map[int]string {m:=map[int]string{1:"a",2:"b"};m[1],m[2]=m[2],m[1];return m}`, map[int]string{1: "b", 2: "a"}},
		{"returnNil", `func f() map[int]string { return nil }`, map[int]string(nil)},
		{"namedScalars", `type K string; type V int; func f() V {m:=map[K]V{"x":42};return m["x"]}`, 42},
		{"alias", `type M map[string]int; func set(x M){ x["x"]+=4 };func f() int {m:=M{"x":38};set(m);return m["x"]}`, 42},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tt.src, nil), "f")
			if got := ixgotest.Call(t, f).Interface(); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestNestedMaps(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Tree map[string]Tree
	type A map[int]B
	type B map[string]A
	type Set[K comparable] map[K]map[string]int
	func run() bool {
		t:=Tree{"child":{}, "nil":nil}
		if v,ok:=t["nil"]; !ok || v!=nil {return false}
		if v,ok:=t["absent"]; ok || v!=nil || t["absent"]["x"]!=nil {return false}
		t["child"]["parent"]=t
		t["child"]["parent"]["added"]=Tree{}
		if len(t)!=3 || t["added"]==nil {return false}
		view:=reflect.TypeOf(t)
		if view.Elem()!=view || view.Kind()!=reflect.Map {return false}
		a:=A{1:{}}
		a[1]["cycle"]=a
		var x any=a
		if _,ok:=x.(map[int]map[string]A); ok {return false}
		delete(x.(A)[1]["cycle"],1)
		if len(a)!=0 {return false}
		index:=Set[string]{"a":{"one":1},"b":{"two":2}}
		index["a"],index["b"]=index["b"],index["a"]
		for _,row:=range index { row["sum"]=row["one"]+row["two"] }
		alias:=index["b"]
		clear(index)
		return len(index)==0 && alias["one"]==1 && alias["sum"]==1
	}
	func export() Tree {return nil}
	func boxed() any {return Tree{}}
	`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, program, true)
		i := ixgotest.New(t, program)
		if _, err := i.Bind("export"); err == nil {
			t.Fatal("exposed recursive map")
		}
		if _, err := ixgotest.Bind(t, i, "boxed").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
			t.Fatal(err)
		}
	}
}

func TestMapCallbacks(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Handler func(...int) int
	func run() bool {
		n:=0
		fs:=map[string]Handler{"inc":func(a ...int) int { for _,v:=range a {n+=v}; return n }}
		fs["again"]=fs["inc"]
		if fs["empty"]!=nil || fs["inc"](3,4)!=7 {return false}
		m:=map[string]chan int{"result":make(chan int,1)}
		m["result"]<-fs["again"](35)
		close(m["result"])
		return <-m["result"]==42 && m["unknown"]==nil
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestMapErrors(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `func f(){var m map[int]int;m[1]++}`, nil), "f")
	if _, err := f.Call(); err == nil || !strings.Contains(err.Error(), "nil map") {
		t.Fatalf("nil write: %v", err)
	}
	for _, src := range []string{`func f(){_ = map[int][1<<28]int{}}`, `func f(){for range map[string][]chan [1<<28]int{} {}}`} {
		if _, err := compiler.Compile("bad.go", "package main\n"+src, nil); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestMapRangeResumption(t *testing.T) {
	p := ixgotest.Compile(t, `import "math"
		func run()int {
			m:=map[string]int{"a":1,"bb":2,"ccc":3}
			n:=0
			for k,v:=range m{n+=len(k)+v;delete(m,k);continue}
			var x,y any
			for x,y=range map[int]string{4:"ok"}{n+=x.(int)+len(y.(string))}
			for _,v:=range map[float64]int{math.NaN():5}{n+=v}
			var empty map[int]bool;for range empty{n++}
            m["clear"]=1; clear(m)
            for range map[int]int{1:1}{n++}
            for k:=range map[int]int{-1:1}{n+=k}
			return n+len(m)
		}`, nil)
	q, err := x.LoadBytecode(ixgotest.Marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, q} {
		f := ixgotest.Func(t, program, "run")
		for _, budget := range []int{1, 1000} {
			f.Budget = budget
			v, err := f.Call()
			for n := 0; n < 300 && err == x.ErrBudget; n++ {
				v, err = f.Resume()
			}
			if err != nil || v.Int() != 23 {
				t.Fatal(v, err)
			}
		}
	}
}

func TestMapMethodKeys(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 type Key interface{ N() int }
 type A int
 func(v A)N()int{return int(v)}
 type B struct{ n int }
 func(v B)N()int{return v.n}
 type Bad []int
 func(v Bad)N()int{return v[0]}
 func invalid()(failed bool){
  defer func(){failed=recover()!=nil}()
  var m map[Key]int
  _=m[Bad{3}]
  return
 }
 func run() bool {
  m:=map[Key]int{A(3):8,B{3}:10,nil:5}
  var k Key=A(3)
  m[k]++
  if n,ok:=m[B{3}]; !ok||n!=10||len(m)!=3||m[nil]!=5{return false}
  delete(m,nil)
  var total int
  for k,v:=range m{total+=k.N()+v}
  r:=map[reflect.Type]int{reflect.TypeFor[int]():7}
  for k:=range r{ if k.Kind()!=reflect.Int{return false} }
  return total==25&&r[reflect.TypeOf(1)]==7&&invalid()
 }`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestMapEmptyStructElements(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 type Element struct{}
 type Values map[string]Element
 func (Element) Back() Values { return nil }
 func run() bool {
  var empty Values
  v,ok:=empty["missing"]
  if ok || v != (Element{}) || empty["missing"].Back()!=nil {return false}
  m:=Values{"present":{}}
  if v,ok:=m["present"]; !ok || v!=m["absent"] {return false}
  m["again"]=m["absent"]
  n:=0
  for k,v:=range m{if v.Back()!=nil||reflect.TypeOf(v).Name()!="Element"{return false};delete(m,k);n++}
  s:=map[int]struct{}{5:{}}
  _,ok=s[5]
  return len(m)==0 && n==2 && ok && s[5]==s[6]
 }
 func scriptOnly()Values{return nil}
 `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, prog, true)
		if _, err := ixgotest.New(t, prog).Bind("scriptOnly"); err == nil {
			t.Fatal("exposed private map storage")
		}
	}
}

func TestMapRecordValues(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Cell struct{ N int; A [2]int }
 type Node struct{
    Cell
    Values []int
    Ptr *int
    Edges map[int]Node
 }
 func (n Node) Bump() int { n.N++; return n.N }
 type Tree map[string]struct{ Next Tree }
 func run() bool {
    var empty map[string]Node
    v,ok:=empty["missing"]
    if ok || v.N!=0 || v.A[1]!=0 || v.Edges!=nil || empty["x"].Bump()!=1{return false}
    v.A[1]=3
    if empty["x"].A[1]!=0{return false}
    x:=4
    n:=Node{Cell{1,[2]int{2}},[]int{3},&x,map[int]Node{1:{Cell:Cell{7,[2]int{}}}}}
    m:=map[string]Node{"a":n}
    n.N++
    n.A[0]++
    m["b"]=n
    n.N++
    n.A[0]++
    if m["a"].N!=1 || m["a"].A[0]!=2 || m["b"].N!=2 || m["b"].A[0]!=3{return false}
    v,ok=m["a"]
    if !ok || v.Bump()!=2{return false}
    v.N++
    v.A[0]++
    v.Values[0]++
    *v.Ptr++
    v.Edges[2]=v
    for k,item:=range m{
        prev:=item.N
        item.N++
        item.A[0]++
        if m[k].N!=prev || m[k].A[0]!=prev+1{return false}
    }
    if m["a"].N!=1 || m["a"].A[0]!=2 || n.Values[0]!=4 || x!=5 || n.Edges[2].N!=2{return false}
    m["a"],m["b"]=m["b"],m["a"]
    delete(m,"b")
    if m["a"].N!=2 || m["b"].N!=0 || m["a"].Edges[1].N!=7{return false}
    h:=Tree{"root":{Next:Tree{}}}
    h["root"].Next["cycle"]=struct{Next Tree}{h}
    return len(h["root"].Next["cycle"].Next)==1
 }
 `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, prog, true)
	}
}

func TestMapRecordBoundary(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Key struct{ N int }
 type S struct{ X int }
 type Other struct{ X int }
 var data = map[Key]S{{3}:{7}}
 func run() bool {
    var boxed any=data
    if _,ok:=boxed.(map[Key]Other);ok{return false}
    m:=boxed.(map[Key]S)
    for k,v:=range m{v.X++;if v.X!=8 || m[k].X!=7{return false}}
    return data[Key{3}].X==7
 }
 func provide()map[Key]S{return data}
 func consume(map[string]S){}
 `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, prog, true)
		i := ixgotest.New(t, prog)
		if _, ok := i.Global("data"); ok {
			t.Fatal("exposed record map")
		}
		for _, name := range []string{"provide", "consume"} {
			if _, err := i.Bind(name); err == nil {
				t.Fatal("bound", name)
			}
		}
	}
}

func TestMapNumericWidths(t *testing.T) {
	const src = `
	type Key int64
	type Score byte
	func run() bool {
		k:=Key(1<<55+17)
		m:=map[Key]Score{k:255}
		m[k]++
		if n,ok:=m[k]; !ok || n!=0 {return false}
		m[-k]=42
		for id,v:=range m { if m[id]!=v {return false}; delete(m,id) }
		f:=map[float32]int16{0.25:-5}
		f[0.25]-=2
		c:=map[complex128]complex64{1+2i:3+4i}
		for k,v:=range c {if k!=1+2i || v!=3+4i{return false}}
		return len(m)==0 && f[0.25]==-7
	}
	func snapshot() map[uint64]int8 {return map[uint64]int8{1<<63+3:-7}}
	`
	p := ixgotest.Compile(t, src, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, program, true)
		got := ixgotest.Run(t, program, "snapshot").Interface()
		if !reflect.DeepEqual(got, map[uint64]int8{1<<63 + 3: -7}) {
			t.Fatal(got)
		}
	}
}

func TestMapInterfaceValues(t *testing.T) {
	p := ixgotest.Compile(t, `
	type I interface { N() int }
	type V struct{ n int }
	func (v V) N()int{return v.n}
	type P int
	func (p *P) N()int{ if p==nil{return 42};return int(*p) }
	type Problem string
	func (p Problem) Error()string{return string(p)}
	func run()bool{
		v:=V{7}
		m:=map[int]I{0:nil,1:v,2:(*P)(nil)}
		v.n=35
		m[3]=v
		if z,ok:=m[0];!ok||z!=nil||m[4]!=nil||m[2]==nil{return false}
		if m[1].N()!=7||m[2].N()!=42||m[3].N()!=35{return false}
		total:=0
		for _,a:=range m {if a!=nil {total+=a.N()}}
		errs:=map[string]error{"name":Problem("missing")}
		return total==84 && errs["name"].Error()=="missing"
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestMapRangeLiveEntries(t *testing.T) {
	p := ixgotest.Compile(t, `
	func run() bool {
		m := map[int]int{1:1,2:1,3:1,4:1}
		n := 0
		for _, v := range m {
			n += v
			for k := range m { m[k] = 2 }
		}
		if n != 7 { return false }
		for range m { n++; clear(m) }
		return n == 8
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestSliceMapCursorAcrossCalls(t *testing.T) {
	p := ixgotest.Compile(t, `
 func depth(n int, change func()) {
   if n==0 {change(); return}
   depth(n-1,change)
 }
 func run()(ok bool) {
   m:=map[int][]int{1:{1},2:{1},3:{1},4:{1}}
   n:=0
   for k,v:=range m {
     n+=v[0]
     depth(40,func(){
       delete(m,k)
       for id:=range m {m[id]=[]int{2}}
     })
   }
   if n!=7 || len(m)!=0 { return false }
   defer func(){ok=recover()!=nil}()
   for _,v:=range map[int][]int{1:nil} { n+=v[0] }
   return false
 }`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
