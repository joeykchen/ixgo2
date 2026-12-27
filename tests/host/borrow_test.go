//go:build !ixgo2_noreflect

package host_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectBorrowedArguments(t *testing.T) {
	h := x.Bindings{
		"host.Rows": func(tail, head [][]int) bool {
			if len(tail) != 2 || cap(head) != 2 || tail[1] != nil || head[1] == nil {
				return false
			}
			head[0][0]++
			head[1] = []int{7}
			if len(tail[0]) != 1 || tail[0][0] != 7 {
				return false
			}
			tail[1] = head[0]
			return true
		},
		"host.Map": func(a, b map[string][]int) bool {
			a["old"][0]++
			b["new"] = a["old"]
			delete(a, "old")
			_, ok := b["old"]
			return !ok && a["new"][0] == 4 && b["nil"] == nil
		},
		"host.Ptr": func(p, q *int, v any) bool {
			*p = 23
			return p == q && p == v && *q == 23
		},
		"host.Send":    func(c chan<- int) { c <- 6 },
		"host.Recv":    func(c <-chan int) int { return <-c },
		"host.Id":      func(c chan int) chan int { return c },
		"host.Channel": func(c chan int) int { return len(c) },
		"host.Nil": func(s [][]int, m map[string][]int, p *int, ch chan int) bool {
			return s == nil && m == nil && p == nil && ch == nil
		},
		"host.Empty": func(s [][]int, m map[string][]int) bool { return s != nil && m != nil && len(s) == 0 && len(m) == 0 },
		"host.Tail": func(tail ...[]int) bool {
			if cap(tail) != 2 || len(tail) != 0 {
				return false
			}
			tail = append(tail, []int{9})
			return tail[0][0] == 9
		},
	}
	p := ixgotest.Compile(t, `import ("host"; "unsafe")
 type Num = int
 type Row = []Num
 type Record struct{ Field int }
 func run()int{
  if !host.Nil(nil,nil,nil,nil)||!host.Empty([][]int{},map[string][]int{}){return 1}
  xs:=Row{2}
  rows:=[]Row{xs,{},nil}
  if !host.Rows(rows[1:],rows[:2:2])||rows[1][0]!=7||rows[2][0]!=3||xs[0]!=3{return 2}
  m:=map[string]Row{"old":xs,"nil":nil}
  if !host.Map(m,m)||len(m)!=2||m["new"][0]!=4||rows[2][0]!=4{return 3}
  if !host.Tail(rows[1:1]...)||rows[1][0]!=9{return 4}
  var r Record
  if !host.Ptr(&r.Field,&r.Field,&r.Field)||r.Field!=23{return 5}
  if !host.Ptr(&xs[0],&xs[0],&xs[0])||xs[0]!=23{return 6}
  a:=[2]int{1,2}
  tail:=a[1:]
  if !host.Ptr(&a[1],unsafe.SliceData(tail),&tail[0])||a[1]!=23{return 8}
  ch:=make(chan Num,1)
  host.Send(ch)
  if host.Id(nil)!=nil||host.Id(ch)!=ch||host.Channel(ch)!=1||host.Recv(ch)!=6||len(ch)!=0{return 7}
  return 42
 }`, h)
	image := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(image, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, q} {
		if got := ixgotest.Run(t, program, "run").Int(); got != 42 {
			t.Fatalf("check %d failed", got)
		}
	}
	h["host.Ptr"] = func(*int8, *int8, any) bool { return false }
	if _, err := (x.LoadOptions{}).LoadBytecode(image, h); err == nil {
		t.Fatal("accepted a changed pointer signature")
	}
}

func TestBorrowedMapEdits(t *testing.T) {
	h := x.Bindings{"edit": func(a, b, again map[uint16][]byte, c map[uint16]any) {
		a[0] = a[0][1:2:3]
		delete(a, 1)
		again[2] = nil
		b[0] = again[0]
		b[1] = []byte{}
		c[1], c[2] = nil, 42
		delete(c, 0)
	}}
	p := ixgotest.Compile(t, `func run()bool{
		row := []byte{1,2,3}
		a := map[uint16][]byte{0:row,1:nil}
		b := map[uint16][]byte{}
		c := map[uint16]any{0:nil,1:1}
		edit(a,b,a,c)
		_, removed := a[1]
		empty, added := a[2]
		v, ok := c[1]
		b[0][0]++
		return len(a)==2 && !removed && added && empty==nil &&
			len(a[0])==1 && cap(a[0])==2 && a[0][0]==3 && row[1]==3 &&
			len(b)==2 && b[1]!=nil && len(c)==2 && ok && v==nil && c[2].(int)==42
	}`, h)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !ixgotest.Run(t, prog, "run").Bool() {
			t.Fatal("lost map edits or slice alias")
		}
	}
}

func TestBorrowedRowHeaders(t *testing.T) {
	h := x.Bindings{"edit": func(a, again map[string][]int, b map[int][]byte, c map[int][]string, d map[string][]float64) {
		a["limit"] = a["limit"][:1:1]
		a["empty"] = []int{}
		a["nil"] = nil
		a["replace"] = a["other"]
		again["alias"] = again["replace"][:0]
		delete(b, 0)
		b[1] = []byte{42}
		c[1] = c[1][1:]
		d["x"] = append(d["x"], 3.5)
	}}
	p := ixgotest.Compile(t, `func run()bool{
		row:=[]int{1,2,3}
		other:=[]int{4,5,6}
		a:=map[string][]int{"limit":row[:1],"empty":nil,"nil":{},"replace":row,"other":other}
		b:=map[int][]byte{0:{1}}
		c:=map[int][]string{1:{"a","b"}}
		d:=map[string][]float64{"x":nil}
		edit(a,a,b,c,d)
		a["alias"][:1][0]++
		_,found:=b[0]
		return cap(a["limit"])==1 && a["empty"]!=nil && a["nil"]==nil &&
			len(a["alias"])==0 && cap(a["alias"])==3 && a["replace"][0]==5 &&
			other[0]==5 && row[0]==1 && !found && len(b)==1 && b[1][0]==42 &&
			len(c[1])==1 && c[1][0]=="b" && d["x"][0]==3.5
	}`, h)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !ixgotest.Run(t, prog, "run").Bool() {
			t.Fatal("lost row header, backing array or map key")
		}
	}
}

func TestBorrowedMapDuringRange(t *testing.T) {
	h := x.Bindings{"update": func(m map[int][]int) {
		for k := range m {
			m[k] = []int{42}
		}
	}}
	p := ixgotest.Compile(t, `func run()bool{
		m := make(map[int][]int)
		for i:=0;i<64;i++ {m[i]=[]int{0}}
		seen := [64]bool{}
		count := 0
		for k,v := range m {
			if seen[k] || (count>0 && v[0]!=42) {return false}
			seen[k]=true
			if count==0 {update(m)}
			count++
		}
		return count==64
	}`, h)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !ixgotest.Run(t, prog, "run").Bool() {
			t.Fatal("invalidated an active map range")
		}
	}
}

func TestBorrowedNarrowRows(t *testing.T) {
	h := x.Bindings{"edit": func(m, alias map[uint16][]uint16, step int) {
		switch step {
		case 0:
			m[0][0]++
		case 1:
			alias[0] = m[0][:1:1]
		case 2:
			m[1] = []uint16{}
		case 3:
			m[1] = nil
		case 4:
			alias[4] = m[0]
			delete(m, 3)
			panic("after swap")
		case 5:
			m[0], alias[2] = m[2], m[0]
		}
	}}
	p := ixgotest.Compile(t, `func update(m map[uint16][]uint16, step int) (caught bool) {
		defer func(){ caught = recover() != nil }()
		edit(m, m, step)
		return
	}
	func run() bool {
		row := []uint16{41, 0}
		m := map[uint16][]uint16{0:row, 1:nil, 2:{7}, 3:nil}
		if update(m,0) || row[0]!=42 || update(m,1) || cap(m[0])!=1 { return false }
		if update(m,2) || m[1]==nil || update(m,3) || m[1]!=nil { return false }
		if !update(m,4) || len(m)!=4 { return false }
		if _, ok:=m[3]; ok { return false }
		m[4][0]++
		if update(m,5) { return false }
		return m[0][0]==7 && m[2][0]==43 && row[0]==43
	}`, h)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		ixgotest.CheckRun(t, prog)
	}
}

func TestBorrowedMapAllocations(t *testing.T) {
	t.Run("direct", checkRowAllocs[int, int])
	t.Run("narrow key", checkRowAllocs[uint16, int])
	t.Run("narrow row", checkRowAllocs[int, uint16])
	t.Run("both narrow", checkRowAllocs[uint16, uint16])
}

func checkRowAllocs[K, T int | uint16](t *testing.T) {
	src := "type K = " + reflect.TypeFor[K]().String() + "\ntype T = " + reflect.TypeFor[T]().String()
	p := ixgotest.Compile(t, src+`
		var m = make(map[K][]T)
		func init(){for i:=0;i<128;i++{m[K(i)]=[]T{T(i)}}}
		func run()int{update(m);return int(m[0][0])}`,
		x.Bindings{"update": func(m map[K][]T) { m[0] = m[42] }})
	f := ixgotest.Func(t, p, "run")
	defer f.Release()
	// After the initial replacement, unchanged rows should share their
	// boxes. Leave room for the reflected call and the native table.
	if got := testing.AllocsPerRun(10, func() {
		if v, err := f.Call(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}); got > 20 {
		t.Fatalf("128-key map allocated %g objects", got)
	}
}

func TestReflectedDynamicBorrow(t *testing.T) {
	h := x.Bindings{"read": func(v any) int64 {
		switch a := v.(type) {
		case int:
			return int64(a)
		case *int:
			*a += 2
			return int64(*a)
		default:
			panic("unexpected projection")
		}
	}}
	p := ixgotest.Compile(t, `func run()bool{
		n:=40
		return read(n)==40 && read(&n)==42 && read(n)==42
	}`, h)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !ixgotest.Run(t, prog, "run").Bool() {
			t.Fatal("lost a dynamic pointer between scalar calls")
		}
	}
}

func TestReflectedNativePointer(t *testing.T) {
	var value uint16
	h := x.Bindings{
		"source": func() *uint16 { return &value },
		"echo": func(p *uint16) *uint16 {
			if p != nil && p != &value {
				t.Fatal("native address changed")
			}
			return p
		},
	}
	p := ixgotest.Compile(t, `func run() bool {
		p := source()
		q := echo(p)
		*q++
		return p == q && echo(nil) == nil
	}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		value = 41
		if !ixgotest.Run(t, q, "run").Bool() || value != 42 {
			t.Fatal("native pointer or typed nil did not round-trip")
		}
	}
}

func TestMapReaderRebind(t *testing.T) {
	h := x.Bindings{"size": func(m map[string][]int) int {
		delete(m, "a")
		return len(m)
	}}
	p := ixgotest.Compile(t, `func run() int {
		m := map[string][]int{"a": {1}}
		return size(m) + len(m)
	}`, h)
	read := x.Bindings{"size": readOnlyMap[func(map[string][]int) int](mapSize)}
	q := ixgotest.Rebind(t, p, read)
	if got := ixgotest.Run(t, q, "run").Int(); got != 2 {
		t.Fatal(got)
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, q, h)} {
		if got := ixgotest.Run(t, prog, "run").Int(); got != 0 {
			t.Fatalf("lost reflected write-back: %d", got)
		}
	}
}

func TestReflectBorrowedPanic(t *testing.T) {
	p := ixgotest.Compile(t, `func update(a [][]byte,m map[int][]byte,p *uint16){
 defer func(){recover()}()
 fail(a,m,p)
 }
 func run()bool{
  a:=[][]byte{nil}
  m:=map[int][]byte{}
  var n uint16
  update(a,m,&n)
  return n==7&&a[0][0]==42&&m[1][0]==42
 }`, x.Bindings{"fail": func(a [][]byte, m map[int][]byte, p *uint16) {
		a[0] = []byte{41}
		m[1] = a[0]
		m[1][0]++
		*p = 7
		panic("abort")
	}})
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("lost writes on panic")
	}
}

func TestReflectBorrowedRejectsUnsafeShapes(t *testing.T) {
	type named int
	for _, f := range []any{
		func(*named) {}, func(chan byte) {}, func(map[float64][]int) {}, func([][]named) {},
		func([][][]int) {}, func([][]any) {}, func([][]int, func()) {},
		func() [][]int { return nil }, func() *named { return nil },
	} {
		if _, err := compiler.Compile("host.go", "package p", x.Bindings{"F": f}); err == nil || !strings.Contains(err.Error(), "host") {
			t.Errorf("%T: %v", f, err)
		}
	}
}

func TestReflectRecordAliases(t *testing.T) {
	h := x.Bindings{
		"forward": func(row, child any, p *int, again any) bool {
			field := reflect.ValueOf(row).Elem().Field(0)
			*p = 41
			*(again.(*int))++
			return field.Addr().Interface() == child && field.Field(0).Addr().Interface() == p && field.Field(0).Int() == 42
		},
		"reverse": func(p *int, child, row any) {
			*p = 21
			reflect.ValueOf(child).Elem().Field(0).SetInt(2 * reflect.ValueOf(row).Elem().Field(0).Field(0).Int())
			panic("abort")
		},
	}
	ixgotest.CheckBoundString(t, `type Inner struct{N int}
 type Outer struct{Child Inner}
 func update(v *Outer){defer func(){ recover() }();reverse(&v.Child.N,&v.Child,v)}
 func run()string{
 v:=Outer{}
 if !forward(&v,&v.Child,&v.Child.N,&v.Child.N)||v.Child.N!=42{return "forward"}
 v.Child.N=1; update(&v)
 if v.Child.N!=42{return "reverse"}
 return "ok"
 }`, h, "ok")
}

// Overlapping argument windows share a temporary, including unused capacity.
// Replacing its last row must not box every preceding nil slice on return.
func TestReflectBorrowedWindows(t *testing.T) {
	p := ixgotest.Compile(t, `func run(n int) bool {
 rows:=make([][]byte,n)
 set(rows[n/2:], rows[:0], rows[1:n-1:n-1])
 return rows[0]==nil&&rows[n-1][0]==42
 }`, x.Bindings{"set": func(tail, all, middle [][]byte) {
		all = all[:cap(all)]
		all[len(all)-1] = []byte{41}
		tail[len(tail)-1][0]++
	}})
	f := ixgotest.Func(t, p, "run")
	allocs := func(n int) float64 {
		return testing.AllocsPerRun(10, func() {
			v, e := f.Call(x.Int(n))
			if e != nil || !v.Bool() {
				t.Fatal(v, e)
			}
		})
	}
	if small, large := allocs(8), allocs(128); large > small+2 {
		t.Fatalf("nil rows caused per-element allocations: %g to %g", small, large)
	}
}

func TestReentrantPointers(t *testing.T) {
	ixgotest.CheckBoundString(t, `func run()string{
		x:=39
		p:=alias(&x)
		if p!=&x||alias(nil)!=nil{return "detached"}
		n:=change(&x,func()int{
			if x!=40{panic("stale")}
			x++
			return x
		})
		if n!=41||x!=42{return "lost write"}
		if call(func(p *int){*p+=2})!=42{return "callback pointer"}
		return "ok"
	}`, x.Bindings{
		"alias": func(x *int) *int { return x },
		"change": func(p *int, cb func() int) int {
			*p++
			n := cb()
			*p++
			return n
		},
		"call": func(cb func(*int)) int { n := 40; cb(&n); return n },
	}, "ok")
}

func TestHostInterfaceContainers(t *testing.T) {
	checkHostResult(t, `import "example/host"
	func run()int{
		s:=[]any{host.ID(40)}
		m:=map[string]any{"n":1}
		host.Add(s,m)
		return int(s[0].(host.ID))+m["n"].(int)
	}`, x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"example/host.Add": func(s []any, m map[string]any) {
			s[0] = s[0].(HostID) + 1
			m["n"] = m["n"].(int)
		},
	}, 42)
}

func TestCallbackReturnsClosure(t *testing.T) {
	checkHostResult(t, `func run()int{
		x:=40
		return host(func()func(int)int{return func(y int)int{x+=y;return x}})
	}`, x.Bindings{"host": func(fn func() func(int) int) int {
		add := fn()
		add(1)
		return add(1)
	}}, 42)
}

func TestReflectedPointerCallback(t *testing.T) {
	var saved func(*int, *int, ...int) int
	call := func() int {
		n := 40
		if got := saved(&n, &n, 2); got != n {
			panic("lost write")
		}
		return n
	}
	b := x.Bindings{"save": func(fn func(*int, *int, ...int) int) int {
		saved = fn
		return call()
	}}
	p := ixgotest.Compile(t, pointerCallback, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if got := ixgotest.Run(t, prog, "run").Int(); got != 42 || call() != 42 || saved(nil, nil) != 42 {
			t.Fatal(got)
		}
		n := 40
		if got := catchPanic(func() { saved(&n, &n) }); got != "missing delta" {
			t.Fatal(got)
		}
	}
}

func TestRetainedCallbackReturnsClosure(t *testing.T) {
	var saved func() func(int) int
	b := x.Bindings{"save": func(fn func() func(int) int) { saved = fn }}
	p := ixgotest.Compile(t, `func run(){
		x:=40
		save(func()func(int)int{return func(y int)int{x+=y;return x}})
	}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		ixgotest.Run(t, prog, "run")
		add := saved()
		if add == nil || add(1) != 41 || add(1) != 42 {
			t.Fatal("lost closure")
		}
	}
}

func TestCallbackReceivesBorrowedPointer(t *testing.T) {
	b := x.Bindings{"edit": func(p *int, cb func(*int)) {
		*p++
		cb(p)
		if *p != 42 {
			panic("lost callback write")
		}
	}}
	p := ixgotest.Compile(t, `func run() int {
		n := 40
		edit(&n,func(p *int) {
			if p != &n || n!=41 {panic("stale pointer")}
			*p++
		})
		return n
	}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if got := ixgotest.Run(t, prog, "run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

func TestDistinctBorrowedPointersOnReentry(t *testing.T) {
	b := x.Bindings{"edit": func(a, b, again *int, visit func(*int, *int)) *int {
		if a != again || a == b {
			panic("wrong addresses")
		}
		*a++
		visit(b, a)
		if *a != 21 || *b != 21 {
			panic("lost updates")
		}
		return b
	}}
	p := ixgotest.Compile(t, `func run()bool{
 a,b:=19,0
 ptr:=edit(&a,&b,&a,func(x,y *int){
 if x!=&b || y!=&a || *y!=20{panic("stale callback")}
 *y++
 *x=*y
 })
 return ptr==&b && a+b==42
 }`, b)
	for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if !ixgotest.Run(t, program, "run").Bool() {
			t.Fatal("lost pointer result")
		}
	}
}

func TestBorrowedPointerConversions(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		host      any
	}{
		{"boxed argument", `func run()bool{n:=40; edit(&n,func(p *int){if p!=&n{panic("address")};*p+=2});return n==42}`, func(v any, cb func(*int)) { cb(v.(*int)) }},
		{"boxed callback", `func run()bool{n:=40; edit(&n,func(v any){p:=v.(*int);if p!=&n{panic("address")};*p+=2});return n==42}`, func(p *int, cb func(any)) { cb(p) }},
		{"pointer result", `func run()bool{n:=40; p:=edit(&n); *p+=2; return p==&n && n==42}`, func(v any) *int { return v.(*int) }},
		{"derived field", `type T struct{N int};type Row struct{T T};func run()bool{
 r:=Row{T{40}}
 p:=edit(&r,func(x *int){if x!=&r.T.N{panic("address")};*x++})
 *p++
 return p==&r.T.N && r.T.N==42
 }`, func(v any, cb func(*int)) *int {
			p := reflect.ValueOf(v).Elem().Field(0).Field(0).Addr().Interface().(*int)
			cb(p)
			return p
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := x.Bindings{"edit": tc.host}
			p := ixgotest.Compile(t, tc.src, b)
			for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
				if !ixgotest.Run(t, program, "run").Bool() {
					t.Fatal("lost borrowed pointer")
				}
			}
		})
	}
}
