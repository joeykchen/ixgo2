package stdlib_test

import (
	"bytes"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScriptPrintMethods(t *testing.T) {
	var out bytes.Buffer
	p := ixgotest.Compile(t, `
	import ( f "fmt"; "bytes" )
	type Value struct{n int}
	func(v Value)String() string {v.n++; return f.Sprint(v.n)}
	type Both struct{Value}
	func(b Both)Error() string {return "err"}
	type Buffer struct{*bytes.Buffer}
	func pair()(Value,Both){return Value{4},Both{}}
	func run() string {
		v:=Value{3}
		b:=&Buffer{bytes.NewBufferString("ab")}
		defer f.Println(b)
		before:=f.Sprint(1,v,2,"/",b,3)
		b.WriteByte('c')
		return before+" "+f.Sprint(pair())+" "+f.Sprint(v.n)
	}`, x.PrintBindings(&out))
	fn := ixgotest.Func(t, p, "run")
	fn.Budget = 1
	got, err := fn.Call()
	for n := 0; n < 2000 && err == x.ErrBudget; n++ {
		got, err = fn.Resume()
	}
	if err != nil || got.Text() != "1 4 2/ab 3 5 err 3" || out.String() != "abc\n" {
		t.Fatalf("%v %v %q", got, err, out.String())
	}
}

func TestPrintNamedScalars(t *testing.T) {
	var out bytes.Buffer
	ixgotest.CheckBoundString(t, `
	import "fmt"
	type T int
	var calls int
	func (t T) String() string { calls++; return fmt.Sprintf("T%d", t) }
	const a T = 2
	func run() string {
		v := a
		var boxed any = v
		println(a, v)
		s := fmt.Sprintf("%v,%v,%v/%+v/%T,%T/%d,%d", a, v, boxed, a, v, boxed, v, boxed)
		return s + "/" + fmt.Sprint(a, v, boxed) + "/" + fmt.Sprint(calls)
	}`, x.PrintBindings(&out), "T2,T2,T2/T2/main.T,main.T/2,2/T2 T2 T2/7")
	if got := out.String(); got != "2 2\n2 2\n" {
		t.Fatalf("println output = %q", got)
	}
}

func TestScalarPrintSelection(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	type Both int
	func (Both) String() string { panic("Error must take precedence") }
	func (Both) Error() string { return "oops" }
	type Word string
	func (Word) String() string { return "word" }
	type Other int
	func (Other) String() int { return 0 }
	func run() string {
		v := Both(3)
		return fmt.Sprintf("%s %q %x %X", v, v, v, any(v)) + "/" + fmt.Sprint(1, Word(""), Other(2))
	}`, nil)
	testFormat(t, p, `oops "oops" 6f6f7073 6F6F7073/1word2`)
}

func TestPrintNilMethodReceivers(t *testing.T) {
	testFormat(t, ixgotest.Compile(t, `
	import "fmt"
	type N int
	func (n N) String() string { return fmt.Sprint(int(n)) }
	type P int
	func (p *P) String() string {
		if p == nil { return "nil receiver" }
		return "present"
	}
	func run() string {
		var n fmt.Stringer = (*N)(nil)
		v := N(42)
		return fmt.Sprintf("%[1]T %[1]v %[1]q %s %v %v", n, (*P)(nil), &v, new(P))
	}`, nil), "*main.N <nil> <nil> nil receiver 42 present")
}

func TestSprintInterfaceSpacing(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	type Label string
	func (Label) String() string { return "label" }
	type Code int
	func (Code) Error() string { return "code" }
	func run() string {
		var label any = Label("unused")
		var code error = Code(42)
		return fmt.Sprint(1, label, 2, code, 3) + "/" + fmt.Sprintln(label, code)
	}`, nil)
	testFormat(t, p, "1label2 code 3/label code\n")
}

func TestPrintMethodScope(t *testing.T) {
	p := ixgotest.Compile(t, `import "fmt";type T struct{};func(T)String()int{return 1};func run()string{return fmt.Sprint(&T{})}`, nil)
	testFormat(t, p, "&{}")
	const src = `package main;type T struct{};func(T) String() string{return "abc"};func run(){println(T{})}`
	if _, err := compiler.Compile("script.go", src, nil); err == nil {
		t.Error("builtin println accepted a struct")
	}
}

func TestPrintRecords(t *testing.T) {
	var out bytes.Buffer
	const src = `
	import "fmt"
	type T struct{ x int; y string; z float64 }
	func run() string {
		a:=T{2,"ok",1.5}
		defer println(a)
		a.x=3
		return fmt.Sprint(a,a)
	}`
	if _, err := compiler.Compile("script.go", "package main\n"+src, x.PrintBindings(&out)); err == nil {
		t.Fatal("default println accepted a struct")
	}
	p := ixgotest.Compile(t, src, x.PrintAnyBindings(&out))
	got := ixgotest.Run(t, p, "run").Text()
	if got != "{3 ok 1.5} {3 ok 1.5}" || out.String() != "{2 ok 1.5}\n" {
		t.Fatalf("got %q, %q", got, out.String())
	}
}

func TestScriptFormat(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "fmt"
 type Point struct{X,Y int}
 func run()string{
  var nilPoint *Point
  n:=0
  next:=func()*Point{n++;return &Point{2,3}}
  var v any=next()
  s:=fmt.Sprintf("%%T %T %T %T %v %v %d", next(),v,nilPoint,nilPoint,Point{4,5},n)
  return fmt.Errorf("%s %v",s,next()).Error()
 }`, nil)
	if got := ixgotest.Run(t, p, "run").Text(); got != "%T *main.Point *main.Point *main.Point <nil> {4 5} 2 &{2 3}" {
		t.Fatal(got)
	}
}

func TestCustomFormatBinding(t *testing.T) {
	p := ixgotest.Compile(t, `import "fmt";func run()string{return fmt.Sprintf("%T",42)}`, x.Bindings{
		"fmt.Sprintf": func(format string, args ...any) string {
			if len(args) != 1 || args[0] != 42 {
				t.Fatal(args)
			}
			return format
		},
	})
	if got := ixgotest.Run(t, p, "run").Text(); got != "%T" {
		t.Fatal(got)
	}
}

func TestPrintRecordPointers(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	type Point struct{ X, Y int }
	func (*Point) Sum() int { return 0 }
	func run() string {
		p := &Point{2,3}
		var v any = p
		var zero *Point
		return fmt.Sprintf("%+v %v %+v %+v", p, v, v, zero)
	}`, nil)
	testFormat(t, p, "&{X:2 Y:3} &{2 3} &{X:2 Y:3} <nil>")
}

func TestPrintNestedRecords(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	type V struct{ N int }
	func run() string {
		v := map[string][]V{"b":{{1}}, "a":{{2}}}
		return fmt.Sprintf("%+v", v) + " " + fmt.Sprint([1]V{{3}})
	}`, nil)
	testFormat(t, p, "map[a:[{N:2}] b:[{N:1}]] [{3}]")
}

func testFormat(t *testing.T, p *x.Program, want string) {
	t.Helper()
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		if got := ixgotest.Run(t, prog, "run").Text(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestPrintEmbeddedAndBlankFields(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	type Pair struct { X, Y int }
	type Row struct {
		Pair
		_ struct{ N uint32 }
		A [2]byte
		_ [0]int
	}
	func run() string {
		v := Row{Pair:Pair{1,2}, A:[2]byte{3,4}}
		var x any = v
		return fmt.Sprint(v) + "/" + fmt.Sprintf("%v/%+v", x, v)
	}`, nil)
	testFormat(t, p, "{{1 2} {0} [3 4] []}/{{1 2} {0} [3 4] []}/{Pair:{X:1 Y:2} _:{N:0} A:[3 4] _:[]}")
}
