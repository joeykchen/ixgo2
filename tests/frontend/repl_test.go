package frontend_test

import (
	"fmt"
	"go/ast"
	"go/token"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestEvalState(t *testing.T) {
	count := 0
	r := compiler.NewRepl(x.Bindings{"next": func() int { count++; return count }})
	for _, tc := range []struct{ in, want string }{
		{"n:=next()", "[]"}, {"n+2", "[3 int]"}, {"f:=func()int{return n}", "[]"}, {"n+=2", "[]"}, {"f()", "[3 int]"},
		{"p:=&n", "[]"}, {"var j int", "[]"}, {"*p++", "[]"}, {"n", "[4 int]"},
		{"func init(){n++}", "[]"}, {"func init(){j+=2}", "[]"}, {"n+j", "[7 int]"},
		{"func pair()(int,int){return n,j}", "[]"}, {"pair()", "[5 int 2 int]"},
		{"func(w int){n+=w}(10)", "[]"}, {"n", "[15 int]"},
	} {
		_, got, err := r.Eval(tc.in)
		if err != nil || fmt.Sprint(got) != tc.want {
			t.Fatalf("%s %v %v want %s", tc.in, got, err, tc.want)
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
}

func TestEvalRecovery(t *testing.T) {
	r := compiler.NewRepl(nil)
	if _, _, err := r.Eval("v:=41"); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"v:=1", "var q = unknown", "func foo( {", "for {}"} {
		r.Budget = 20
		if _, _, err := r.Eval(src); err == nil {
			t.Errorf("%s unexpectedly succeeded", src)
		}
		if _, v, err := r.Eval("v+1"); err != nil || fmt.Sprint(v) != "[42 int]" {
			t.Fatal(v, err)
		}
	}
}

func TestEvalImports(t *testing.T) {
	r := compiler.NewRepl(x.Bindings{"sample/counter": x.SourcePackage{"counter.go": `package counter
 var V=41
 func init(){V++}
 func Get()int{return V}
 `}})
	for _, tc := range []struct{ src, want string }{
		{"n:=1", "[]"}, {"func work() int{return n+1}", "[]"}, {"fn := func()int{return work()}", "[]"},
		{`import "sample/counter"`, "[]"}, {"counter.Get()", "[42 int]"}, {"counter.V++", "[]"},
		{`import "runtime"`, "[]"}, {"counter.Get()", "[43 int]"}, {"n++", "[]"}, {"fn()", "[3 int]"},
	} {
		if _, got, err := r.Eval(tc.src); err != nil || fmt.Sprint(got) != tc.want {
			t.Fatalf("%s %v %v", tc.src, got, err)
		}
	}
}

func TestEvalResults(t *testing.T) {
	r := compiler.NewRepl(nil)
	for _, tc := range []struct{ src, want string }{
		{"1<<100", "[1267650600228229401496703205376 untyped int]"},
		{"-1<<100", "[-1267650600228229401496703205376 untyped int]"},
		{"type Point struct{X int}", "[]"},
		{"func pair()(*Point,int){return &Point{5},6}", "[]"},
		{"pair()", "[&{5} *main.Point 6 int]"},
		{"func(p *Point) String() string{return \"x\"}", "[]"},
		{"pair()", "[x *main.Point 6 int]"},
	} {
		if _, got, err := r.Eval(tc.src); err != nil || fmt.Sprint(got) != tc.want {
			t.Fatalf("%s got %v %v want %s", tc.src, got, err, tc.want)
		}
	}
}

func TestEvalFailureState(t *testing.T) {
	for _, inputs := range [][]string{{"n:=1", "p:=&n"}, {"n:=1"}} {
		r := compiler.NewRepl(nil)
		for _, line := range inputs {
			if _, _, err := r.Eval(line); err != nil {
				t.Fatal(err)
			}
		}
		src := r.Source()
		for _, bad := range []string{"}\nfunc init(){n=0", "}\nvar _=struct{}{", "var q=func()int{n=42;panic(1)}()"} {
			if _, _, err := r.Eval(bad); err == nil || src != r.Source() {
				t.Fatalf("accepted or retained %q", bad)
			}
		}
		if _, got, e := r.Eval("n"); e != nil || fmt.Sprint(got) != "[42 int]" {
			t.Fatal(inputs, got, e)
		}
		if _, _, e := r.Eval("q:=9"); e != nil {
			t.Fatal(e)
		}
	}
}

func TestEvalSavedBindings(t *testing.T) {
	r := compiler.NewRepl(nil)
	for _, line := range []string{`import "io"`, "func read(p *int)int{return *p}", "func empty(r io.Reader)bool{return r==nil}", "func twice(n int)int{return 2*n}", "func use(f func(int)int)int{return f(21)}", "var fn=twice"} {
		if _, _, e := r.Eval(line); e != nil {
			t.Fatal(e)
		}
	}
	i := r.Instance()
	ptr, stream, use := ixgotest.Bind(t, i, "read"), ixgotest.Bind(t, i, "empty"), ixgotest.Bind(t, i, "use")
	fn, ok := i.Global("fn")
	if !ok {
		t.Fatal("fn")
	}
	if _, _, e := r.Eval("var other int"); e != nil {
		t.Fatal(e)
	}
	n := 42
	if ixgotest.Call(t, ptr, x.Pointer(&n)).Int() != 42 || !ixgotest.Call(t, stream, x.Any(nil)).Bool() || ixgotest.Call(t, use, fn).Int() != 42 {
		t.Fatal("lost binding")
	}
}

func TestEvalNewInstance(t *testing.T) {
	count := 0
	bindings := x.Bindings{
		"seed":        func() int { count++; return 10 },
		"demo/number": x.SourcePackage{"number.go": "package number;var V=3;func init(){V++}"},
	}
	r := compiler.NewRepl(bindings)
	for _, src := range []string{
		"n:=seed()", "func init(){n++}", "n+=5", "type Cell struct{N int}", "var c Cell", "var a [1]int",
		"a[0]=n", "c.N=7", `import "demo/number"`, "number.V++",
		"var total=n+number.V", "func sum()int{return total+c.N+a[0]+n+number.V}",
	} {
		if _, _, e := r.Eval(src); e != nil {
			t.Fatal(src, e)
		}
	}
	sum := func(i *x.Instance) int { return ixgotest.Invoke(t, i, "sum").Int() }
	if n := sum(r.Instance()); n != 65 || count != 1 {
		t.Fatal(n, count)
	}
	// A new instance runs just declarations, including package variable
	// initializers before init(), without replaying REPL statements.
	for j, p := range []*x.Program{r.Program(), ixgotest.Rebind(t, r.Program(), bindings)} {
		if n := sum(ixgotest.New(t, p)); n != 29 || count != j+2 {
			t.Fatal(n, count)
		}
	}
	if n := sum(r.Instance()); n != 65 {
		t.Fatal(n)
	}
}

func TestEvalWithImports(t *testing.T) {
	r := compiler.NewRepl(nil)
	spec := &ast.ImportSpec{Name: ast.NewIdent("str"), Path: &ast.BasicLit{Kind: token.STRING, Value: `"strings"`}}
	before := r.Source()
	for _, input := range []string{"var x = str.Unknown", "var x = func()int{panic(1)}()"} {
		if _, _, err := r.EvalWithImports(input, spec); err == nil || r.Source() != before || r.Program() != nil {
			t.Fatalf("failed input %s changed declaration scope: %q, %v", input, r.Source(), err)
		}
	}
	if _, _, err := r.EvalWithImports(`s:=str.TrimSpace("  ok")`, spec, spec); err != nil {
		t.Fatal(err)
	}
	spec.Name.Name = "changed"
	if _, v, err := r.Eval(`str.TrimSpace(s)`); err != nil || fmt.Sprint(v) != "[ok string]" {
		t.Fatal(v, err)
	}
}
