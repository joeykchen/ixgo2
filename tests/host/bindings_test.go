package host_test

import (
	"errors"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestCompileASTAndYield(t *testing.T) {
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "job.go", `package task
import "control"
func paused(n int) int { control.Pause(); return n + 1 }
func result() int { return paused(6) * 3 }
`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.CompileAST(nil, file, nil); err == nil {
		t.Fatal("missing file set accepted")
	}
	if _, err := compiler.CompileAST(fs, file, nil); err == nil {
		t.Fatal("unbound function accepted")
	}
	p, err := compiler.CompileAST(fs, file, x.Bindings{"control.Pause": x.Yield{}})
	if err != nil {
		t.Fatal(err)
	}
	f := ixgotest.Func(t, p, "result")
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatalf("suspend: %v", err)
	}
	if got, err := f.Resume(); err != nil || got.Int() != 21 {
		t.Fatalf("resume: %v %v", got, err)
	}
}

func TestProcedure(t *testing.T) {
	var got []any
	store := x.Procedure{
		Signature: reflect.TypeFor[func(string, int, ...bool)](),
		Invoke:    func(values ...any) { got = values },
		MaxArgs:   4,
	}
	p := ixgotest.Compile(t, `func run(){store("result",7,true,false)}`, x.Bindings{"store": store})
	if got != nil {
		t.Fatal("host ran while compiling")
	}
	ixgotest.Run(t, p, "run")
	if !reflect.DeepEqual(got, []any{"result", 7, true, false}) {
		t.Fatal(got)
	}
	for _, source := range []string{`store("result",7,3)`, `store("result",7,true,false,true)`} {
		if _, err := compiler.Compile("bad.go", "package task; func run(){"+source+"}", x.Bindings{"store": store}); err == nil {
			t.Fatalf("accepted %s", source)
		}
	}
	for _, signature := range []reflect.Type{nil, reflect.TypeFor[int](), reflect.TypeFor[func() int](), reflect.TypeFor[func(chan int)]()} {
		store.Signature = signature
		if _, err := compiler.Compile("bad.go", "package task", x.Bindings{"store": store}); err == nil {
			t.Fatalf("accepted %v", signature)
		}
	}
}

func TestImportBindingsArePerProgram(t *testing.T) {
	source := `import (
        alias "fmt"
        "math"
    )
    func run() {alias.Println(math.Abs(-2), "ready")}`
	for _, n := range []float64{8, 11} {
		var values []any
		host := x.Bindings{
			"math.Abs": func(float64) float64 { return n },
			"fmt.Println": x.Procedure{
				Signature: reflect.TypeFor[func(...any)](),
				Invoke:    func(args ...any) { values = args },
			},
		}
		p := ixgotest.Compile(t, source, host)
		ixgotest.Run(t, p, "run")
		if len(host) != 2 || !reflect.DeepEqual(values, []any{n, "ready"}) {
			t.Fatalf("bindings leaked: %v %v", host, values)
		}
	}
	p := ixgotest.Compile(t, `import "math"
    func run()float64{return math.Abs(-2)}`, nil)
	if v := ixgotest.Run(t, p, "run"); v.Float() != 2 {
		t.Fatal(v)
	}
}

func TestHostResultArguments(t *testing.T) {
	p := ixgotest.Compile(t, `import "math"
func pair(x float64)(float64,float64){return x,x+1}
func calc(x float64) int{return int(math.Mod(pair(x)))}
func Frame(n int) int{return calc(float64(n+1))}`, nil)
	f := ixgotest.Func(t, p, "Frame")
	for _, n := range []int{0, 1, 5, 2} {
		if got := ixgotest.Call(t, f, x.Int(n)).Int(); got != n+1 {
			t.Fatalf("Frame(%d) = %d, want %d", n, got, n+1)
		}
	}
}

func TestHostResultArgumentsDefer(t *testing.T) {
	var seen [][]any
	save := func(args ...any) { seen = append(seen, args) }
	bindings := x.Bindings{
		"point":       func(x, y float64) { save(x, y) },
		"fmt.Println": x.Procedure{Signature: reflect.TypeFor[func(...any)](), Invoke: save},
	}
	p := ixgotest.Compile(t, `import "fmt"
var calls int
func pair(n float64)(float64,float64){calls++; return n, n+float64(calls)}
func triple(n int)(int,string,bool){calls++; return n, "ok", n==calls}
func run(){
	defer point(pair(1))
	defer fmt.Println(triple(2))
	fmt.Println(triple(3))
}`, bindings)
	ixgotest.Run(t, p, "run")
	if want := [][]any{{3, "ok", true}, {2, "ok", true}, {1.0, 2.0}}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %v, want %v", seen, want)
	}
}

func TestProcedureMaxArgsAfterExpansion(t *testing.T) {
	store := x.Procedure{Signature: reflect.TypeFor[func(...int)](), Invoke: func(...any) {}, MaxArgs: 1}
	for _, stmt := range []string{"store(pair())", "defer store(pair())"} {
		src := "package task; func pair()(int,int){return 1,2}; func run(){" + stmt + "}"
		if _, err := compiler.Compile("bad.go", src, x.Bindings{"store": store}); err == nil || !strings.Contains(err.Error(), "at most 1") {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

func TestProcedureNilArguments(t *testing.T) {
	var seen [][]any
	save := func(args ...any) { seen = append(seen, args) }
	bindings := x.Bindings{
		"ints":  x.Procedure{Signature: reflect.TypeFor[func([]int, ...[]int)](), Invoke: save},
		"mixed": x.Procedure{Signature: reflect.TypeFor[func([]float64, ...any)](), Invoke: save},
	}
	p := ixgotest.Compile(t, `
func run() {
	var s []int
	ints(nil, s, nil, []int(nil))
	mixed(nil, nil, []int(nil))
	defer mixed(nil, nil)
	defer ints(nil, nil)
}`, bindings)
	ixgotest.Run(t, p, "run")
	want := [][]any{
		{[]int(nil), []int(nil), []int(nil), []int(nil)},
		{[]float64(nil), nil, []int(nil)},
		{[]int(nil), []int(nil)},
		{[]float64(nil), nil},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("got %#v, want %#v", seen, want)
	}
}

func TestBuiltinResultArguments(t *testing.T) {
	p := ixgotest.Compile(t, `
var calls int
func pair(m map[int]int, k int) (map[int]int, int) { calls++; return m, k }
func parts(n int) ([]int, int) { calls++; return []int{7}, n }
func drop(m map[int]int, k int) {
	defer delete(pair(m, k))
	k++
	if calls != 2 { panic("deferred arguments evaluated late") }
}
func run() (int, int, int, int) {
	m := map[int]int{1: 5, 2: 6, 3: 7}
	delete(pair(m, 1))
	drop(m, 2)
	v := append(parts(42))
	return calls, len(m), m[3], v[1]
}`, nil)
	got := ixgotest.Run(t, p, "run").Interface()
	if want := []any{3, 1, 7, 42}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestHostArgumentAndResultWindows(t *testing.T) {
	var calls []int
	p := ixgotest.Compile(t, `
func triple() (int, int, int) { return 1, 2, 3 }
func scalar(n int) int { a,b := pair(n); return join(n, a, b) }
func run(n int) (int, int) {
	defer join(triple())
	return pair(join(n, join(triple()), scalar(n)))
}`, x.Bindings{
		"pair": func(n int) (int, int) { return n, n + 1 },
		"join": func(a, b, c int) int {
			v := a*100 + b*10 + c
			calls = append(calls, v)
			return v
		},
	})
	i := ixgotest.New(t, p)
	if got := ixgotest.Invoke(t, i, "scalar", x.Int(2)).Int(); got != 223 {
		t.Fatalf("scalar = %d", got)
	}
	calls = nil
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 1
	v, err := f.Call(x.Int(2))
	for err == x.ErrBudget {
		v, err = f.Resume()
	}
	if err != nil || !reflect.DeepEqual(v.Interface(), []any{1653, 1654}) || !reflect.DeepEqual(calls, []int{123, 223, 1653, 123}) {
		t.Fatalf("run = %v, %v, calls %v", v.Interface(), err, calls)
	}
}

func TestFormattingBindings(t *testing.T) {
	p := ixgotest.Compile(t, `import "fmt"
func pair() (int,int) {return 4,7}
func run() string {
	defer fmt.Sprint(100)
	return fmt.Sprint(pair()) + fmt.Sprintf(" %s=%d ", "n", 5) + fmt.Sprintln([]int{3,4},nil)
}`, nil)
	got := ixgotest.Run(t, p, "run").Text()
	if got != "4 7 n=5 [3 4] <nil>\n" {
		t.Fatal(got)
	}
	p = ixgotest.Compile(t, `import "fmt"
func run() string { return fmt.Sprint() }`, x.Bindings{
		"fmt.Sprint": func(args ...any) string {
			if args != nil {
				t.Fatal("expected nil variadic tail")
			}
			return "override"
		},
	})
	if got := ixgotest.Run(t, p, "run").Text(); got != "override" {
		t.Fatal(got)
	}
}

func TestOverrideFunction(t *testing.T) {
	src := `func add(a,b int) int {return a+b}
var sum=add(2,3)
func run() int { f:=add;return sum*10+f(3,4) }`
	bindings := x.Bindings{"add": func(a, b int) int { return a * b }}
	i := ixgotest.New(t, ixgotest.Compile(t, src, bindings))
	if v := ixgotest.Invoke(t, i, "run").Int(); v != 72 {
		t.Fatal(v)
	}
	if v := ixgotest.Invoke(t, i, "add", x.Int(4), x.Int(5)).Int(); v != 20 {
		t.Fatal(v)
	}
	if v := ixgotest.Run(t, ixgotest.Compile(t, src, nil), "run").Int(); v != 57 {
		t.Fatal(v)
	}
	for _, bad := range []any{func(a int) int { return a }, nil, 42} {
		if _, err := compiler.Compile("bad.go", "package test;"+src, x.Bindings{"add": bad}); err == nil {
			t.Fatalf("accepted %T", bad)
		}
	}
}

func TestErrorResult(t *testing.T) {
	p := ixgotest.Compile(t, `import "errors"
func run(n int) string {
	v,err:=read(n)
	if err!=nil{return err.Error()}
	if v!=5{panic(errors.New("wrong value"))}
	return "ok"
}`, x.Bindings{"read": func(n int) (int, error) {
		if n == 0 {
			return 0, errors.New("nothing")
		}
		return n + 1, nil
	}})
	f := ixgotest.Func(t, p, "run")
	for _, n := range []int{0, 4, 0, 4} {
		want := "ok"
		if n == 0 {
			want = "nothing"
		}
		if got := ixgotest.Call(t, f, x.Int(n)).Text(); got != want {
			t.Fatal(n, got)
		}
	}
	_, err := f.Call(x.Int(5))
	var pErr *x.PanicError
	if !errors.As(err, &pErr) {
		t.Fatal(err)
	}
	if cause, ok := pErr.Value.(error); !ok || cause.Error() != "wrong value" {
		t.Fatal(pErr.Value)
	}
}

func TestStandardHostValues(t *testing.T) {
	const src = `import ("strings";"path/filepath";"runtime")
	var gc=runtime.GC
	func run()(string,bool){
		gc()
		f:=strings.ToUpper
		s:=strings.Join(strings.Split(f("a/b"),"/"),"/")
		left,right,ok:=strings.Cut(s,"/")
		dir,base:=filepath.Split(s)
		return strings.Repeat(right,2)+base,ok && strings.HasPrefix(dir,left)
	}
	`
	seen := 0
	p := ixgotest.Compile(t, src, x.Bindings{"runtime.GC": func() { seen++ }})
	f := ixgotest.Func(t, p, "run")
	f.Budget = 1
	v, err := f.Call()
	for err == x.ErrBudget {
		v, err = f.Resume()
	}
	if err != nil || seen != 1 || !reflect.DeepEqual(v.Interface(), []any{"BBB", true}) {
		t.Fatal(v.Interface(), seen, err)
	}
}

func TestDynamicHostAdapter(t *testing.T) {
	var seen []any
	p := ixgotest.Compile(t, `func run()(int,bool,bool){
		v,ok:=echo(42).(int)
		var s []int
		return v,ok && echo(nil)==nil,echo(s)!=nil
	}`, x.Bindings{"echo": func(v any) any { seen = append(seen, v); return v }})
	got := ixgotest.Run(t, p, "run").Interface()
	if !reflect.DeepEqual(got, []any{42, true, true}) || !reflect.DeepEqual(seen, []any{42, nil, []int(nil)}) {
		t.Fatal(got, seen)
	}
}

func TestCompileASTOptions(t *testing.T) {
	fs := token.NewFileSet()
	src, err := parser.ParseFile(fs, "use.go", `package main
 import "example/t"
 func run()int{return t.Value()}`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	hosts := x.Bindings{"example/t": x.SourcePackage{"base.go": "package t; const Base=40"}}
	opt := compiler.Options{Patches: map[string]x.SourcePackage{"example/t": {"add.go": `package t
 import "example/t"
 func Value()int{return t.Base+2}`}}}
	p, err := opt.CompileAST(fs, src, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Run(t, p, "run").Int(); got != 42 {
		t.Fatal(got)
	}
	if _, err := compiler.CompileAST(fs, src, hosts); err == nil {
		t.Fatal("patch leaked into default compiler")
	}
}
