package language_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestGenericInstances(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Number int
	type Addable interface{ ~int|~int8|~string|~float64 }
	func add[T Addable](a,b T) T{return a+b}
	func pair[A,B any](a A,b B)(A,B){return a,b}
	func first[T any](xs ...T) T{return xs[0]}
	func run()(int,string,float64,int8,int,string) {
		a,b:=pair[int,string](4,"go")
		return int(add(Number(a),3)), add(b,"!"), add[float64](1,0.25),
			add(int8(127),1),first(42,19),first[string]("ok")
	}
	`, nil)
	inst := ixgotest.New(t, p)
	if _, err := inst.Bind("add"); err == nil {
		t.Fatal("unexpected binding for an uninstantiated signature")
	}
	want := []any{7, "go!", 1.25, int8(-128), 42, "ok"}
	if got := ixgotest.Invoke(t, inst, "run").Interface(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestGenericInferredValues(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	func id[T any](v T)T{return v}
	func pair[A,B any](a A,b B)(A,B){return a,b}
	func forward()func(string)string{return id}
	func apply(fn func(int)int, x int)int{return fn(x)}
	func use[T any](f func(T)T, v T)T{return f(v)}
	var initial = id(42)
	var callback func(int)int = id
	func run()bool{
		var f func(int,string)(int,string)=pair[int]
		x,y:=f(4,"ok")
		return x==4 && y=="ok" && callback(initial)==42 &&
			apply(id,9)==9 && forward()("a")=="a" && use(id[bool],true)
	}
	`, nil))
	if !ixgotest.Invoke(t, inst, "run").Bool() {
		t.Fatal("incorrect function inference")
	}
	if _, err := ixgotest.Bind(t, inst, "apply").Call(ixgotest.Invoke(t, inst, "forward"), x.Int(1)); err == nil {
		t.Fatal("incompatible concrete callback accepted")
	}
}

func TestGenericRecursiveTypes(t *testing.T) {
	p := ixgotest.Compile(t, `
	func product[T ~int](n T) T {
		if n<=1{return T(1)}
		return n*sum(n-1)
	}
	func sum[T ~int](n T)T {
		type Values []T
		values:=make(Values,n)
		for i:=range values {values[i]=T(i+1)}
		var out T
		for _,v:=range values {out+=v}
		return out + product(n-1)
	}
	func run()int{type Local int; return int(product[Local](5))}
	`, nil)
	f := ixgotest.Func(t, p, "run")
	f.Budget = 1
	v, err := f.Call()
	for n := 0; n < 500 && err == x.ErrBudget; n++ {
		v, err = f.Resume()
	}
	if err != nil || v.Int() != 110 {
		t.Fatalf("result %v, %v", v.Interface(), err)
	}
}

func TestGenericBodyScope(t *testing.T) {
	p, err := compiler.CompileFiles(map[string]string{
		"a.go": `package main
			import alias "fmt"
			func formatter[T any](value T) func(T)string {
				return func(next T)string{
					count++
					s:=alias.Sprintf("%v:%d",value,offset(count))
					value=next
					return s
				}
			}`,
		"b.go": `package main
			var count int
			var T = 40
			func run()(string,string,string) {
				a,b:=formatter(42),formatter("q")
				return a(T), b("r"), a(5)
			}`,
	}, x.Bindings{"offset": func(n int) int { return n + 10 }})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{"42:11", "q:12", "40:13"}
	if got := ixgotest.Run(t, p, "run").Interface(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestGenericCompileAST(t *testing.T) {
	fs := token.NewFileSet()
	const src = `package main
	func nilSlice[T any]()bool{var v []T;return v==nil}
	type Number[T ~int] int
	func (v Number[_]) plus(int)int{return int(v)+1}
	func first[T any](x any)bool {
		switch v:=x.(type){case T:return any(v)==x;case int:return false}
		return false
	}
	func run()bool{return nilSlice[int]()&&nilSlice[string]()&&Number[int](5).plus(0)==6&&first[int](42)}
	`
	parse := func(fset *token.FileSet) *ast.File {
		file, err := parser.ParseFile(fset, "input.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	file, before := parse(fs), parse(token.NewFileSet())
	for range 2 {
		p, err := compiler.CompileAST(fs, file, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !ixgotest.Run(t, p, "run").Bool() {
			t.Fatal("wrong generic result")
		}
		if !reflect.DeepEqual(file, before) {
			t.Fatal("generic declaration was mutated")
		}
	}
}

func TestGenericDiagnostics(t *testing.T) {
	for _, c := range []struct{ src, reason string }{
		{"func id[T ~int](n T)T{return n};func run(){id(1.5)}", "satisfy"},
		{"func f[T any](x any){switch x.(type){case T: case T:}}", "duplicate case"},
		{"func f[T any](x interface{M()}){_ = x.(int)}", "impossible type assertion"},
		{"func f[T any](){_ = map[int]int{0:1,0:2}}", "duplicate key"},
		{"func nest[T any](n T){nest(&n)};func run(){nest(1)}", "instantiation cycle"},
		{"func id[T any](x T)T{return x};func run(){id[chan [1<<28]int](nil)}", "array length"},
		{"func makeList[T any]()int{var v []T;return len(v)};func run(){makeList[int]();makeList[[1<<28]int]()}", "array length"},
		{"type S[T any] struct{};func (S[T]) check(){var v []T;_ = v};func run(){S[int]{}.check(); S[[1<<28]int]{}.check()}", "array length"},
	} {
		if _, err := compiler.Compile("bad.go", "package main;"+c.src, nil); err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v", c.src, err)
		}
	}
	if _, err := compiler.Compile("bad.go", "package main;func id[T any](v T)T{return v}", x.Bindings{"id": func(v int) int { return v }}); err == nil {
		t.Fatal("accepted a generic override")
	}
}

func TestGenericChannelAndPointer(t *testing.T) {
	p := ixgotest.Compile(t, `func id[T any](v T)T{return v}
	func addr[T any](v T)*T{return &v}
	func run()int{ch:=make(chan int,1);id(ch)<-7; n:=addr(<-ch); return *id(n)}`, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 7 {
		t.Fatal(got)
	}
}

func TestGenericMethods(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Pair[A,B any] struct{ first A; second B }
	func (p Pair[X,Y]) Values()(X,Y){return p.first,p.second}
	func (p *Pair[X,_]) Set(x X){p.first=x}
	func (p Pair[X,_]) Capture()func() X{return func()X{return p.first}}
	func (p Pair[X,Y]) Recur(n int)X{if n==0{return p.first};return p.Recur(n-1)}
	func (Pair[X,_]) Zero()X{var x X;return x}
	func (Pair[X,_]) First(args ...X)X{return args[0]}
	func holder[X,Y any](p Pair[X,Y])X{return p.Recur(2)}
	type Wrap struct{ Pair[int,string] }
	func run()(int,string,int,string,int,int,string,int){
		w:=Wrap{Pair[int,string]{1,"a"}}
		p:=Pair[string,int]{"x",2}
		old:=w.Values; change:=w.Set; change(5)
		capture:=p.Capture(); (*Pair[string,int]).Set(&p,"y")
		a,b:=old()
		get:=Pair[int,string].Values
		n,_:=get(w.Pair)
		return a,b,n,capture(),holder(w.Pair),w.Zero(),p.First(p.first,"z"),holder(Pair[int,bool]{42,true})
	}`, nil)
	want := []any{1, "a", 5, "x", 5, 0, "y", 42}
	f := ixgotest.Func(t, p, "run")
	f.Budget = 1
	v, err := f.Call()
	for n := 0; n < 500 && err == x.ErrBudget; n++ {
		v, err = f.Resume()
	}
	if err != nil || !reflect.DeepEqual(v.Interface(), want) {
		t.Fatalf("got %#v, %v", v.Interface(), err)
	}
}

func TestGenericMethodDispatch(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Box[T any] struct{v T}
	func (b Box[T]) Get() T { return b.v }
	func (b Box[T]) Each(yield func(T)bool) {yield(b.v)}
	func (b Box[T]) Local() string {type item struct{v T};return reflect.TypeOf(item{}).String()}
	type Wrap struct{Box[int]}
	type GetInt interface {Get()int}
	func run()(int,string) {
		w:=Wrap{Box[int]{42}}
		var g GetInt = w
		f:=g.Get
		n:=0
		for v:=range w.Each {n+=v}
		return f()+n,w.Local()
	}`, nil)
	got := ixgotest.Run(t, p, "run").Interface()
	if !reflect.DeepEqual(got, []any{84, "main.item[int]"}) {
		t.Fatal(got)
	}
}

func TestGenericPrivateFields(t *testing.T) {
	lib := x.SourcePackage{"box.go": `package boxes
		type Box[T any] struct{ value T }
		func Make[T any](v T) Box[T] { return Box[T]{v} }
		func (b Box[T]) Copy() Box[T] { return Box[T]{b.value} }
		func (b Box[T]) Get() T { return b.value }
	`}
	hosts := x.Bindings{"example/boxes": lib}
	p := ixgotest.Compile(t, `import "example/boxes"
		type hidden[T any] struct{ x T }
		func unwrap[T any](v T) T { return hidden[T]{boxes.Make(v).Copy().Get()}.x }
		func run() bool { return unwrap(42) == 42 && unwrap("ok") == "ok" }
	`, hosts)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("instantiations shared a field type")
	}
	_, err := compiler.Compile("main.go", `package main
		import "example/boxes"
		func invalid[T any](v T) boxes.Box[T] { return boxes.Box[T]{v} }
	`, hosts)
	if err == nil || !strings.Contains(err.Error(), "unexported") {
		t.Fatalf("foreign private field: %v", err)
	}
}

func TestGenericTypeSwitchCases(t *testing.T) {
	p := ixgotest.Compile(t, `
	type I interface{n() int}
	type N int
	func (x N) n() int {return int(x)}
	type M int
	func (x M) n() int {return int(x)+1}
	func choose[T any](i I) int {
		switch x := i; v := x.(type) {
		case T:
			switch y := any(v); z := y.(type) {
			case T, N: return func() int { return int(z.(N)) }()+10
			default: return 0
			}
		case N: return int(v)
		case nil: if v==nil {return 1}; return -1
		default: return v.n()
		}
	}
	func run() bool {
		return choose[N](N(2))==12 && choose[N](nil)==1 &&
			choose[int](N(3))==3 && choose[int](M(4))==5
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestGenericImpossibleAssertion(t *testing.T) {
	p := ixgotest.Compile(t, `
	type I interface{ M() }
	type S struct{}
	func(S) M(){}
	func test[T any](x I) (ok bool) {
		v, matches := x.(T)
		if matches { return any(v)==x }
		defer func(){ ok = recover()!=nil }()
		_ = x.(T)
		return false
	}
	func run() bool { return test[int](S{}) && test[S](S{}) }
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestGenericRuntimeExpressions(t *testing.T) {
	p := ixgotest.Compile(t, `
	import . "unsafe"
	func shift[T any]() int64 {
		type uintptr string
		return 1 << Sizeof(*new(T))
	}
	func div[T any]() (ok bool) {
		defer func(){ ok=recover()!=nil }()
		_ = 1 / Sizeof(*new(T))
		return false
	}
	func index[T byte](v T) (ok bool) {
		defer func(){ok=recover()!=nil}()
		_ = "a"[Sizeof(v)+0]
		return false
	}
	func values[T ~int8]() bool {
		v:=map[any]int{int8(0):1,T(0):2}
		switch any(int8(0)){
		case T(0): return len(v)==1 && v[int8(0)]==2 && T(127)+1 == -128
		case int8(0): return false
		}
		return false
	}
	func run() bool {
		return shift[[63]byte]()==-1<<63 && shift[[64]byte]()==0 &&
			div[[0]byte]() && index[byte](0) && values[int8]()
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestGenericRuntimeLength(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Four [4]int
	type Alias = Four
	func deref[T ~[4]int|~[]int](p *T)(ok bool){
		defer func(){ok=recover()!=nil}()
		_=len(*p)
		return false
	}
	func div[T ~[0]int|~[]int](v T)(ok bool){
		defer func(){ok=recover()!=nil}()
		_=1/len(v)
		return false
	}
	func match[T ~[4]int|~[]int](v T)bool{
		type int string
		switch 4 {case cap(v):return true;case 4:return false}
		return false
	}
	func ptr[T ~*[4]int|~[]int](v T)bool{
		switch 4 {case len(v):return true;case 4:return false}
		return false
	}
	func run()bool{
		return deref[Four](nil) && deref[[]int](nil) &&
			div([0]int{}) && div([]int{}) && !div([]int{1}) &&
			match(Alias{}) && match(make([]int,0,4)) && !match(make([]int,4,5)) &&
			ptr((*[4]int)(nil)) && ptr([]int{1,2,3,4}) && !ptr([]int{})
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestSpecializationPreservesRuntimeRounding(t *testing.T) {
	p := ixgotest.Compile(t, `import "math"
	type Number float64
	func neg[T ~float32|~float64]() T {return -T(0)}
	func mul[T ~float32|~float64]() T {return T(0)*(-1)}
	func round[T ~float32|~float64]() T {return T(16777216)+T(1)-T(16777216)}
	func run() bool {
		return math.Signbit(neg[float64]()) && math.Signbit(float64(neg[float32]())) &&
			math.Signbit(float64(mul[Number]())) && !math.Signbit(-float64(0)) &&
			round[float32]() == 0 && round[float64]() == 1
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
