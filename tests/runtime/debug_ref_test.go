package runtime_test

import (
	"go/parser"
	"go/token"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestDebugAccessors(t *testing.T) {
	if (*x.PanicInfo)(nil).FunctionName() != "" || (&x.PanicInfo{}).FunctionName() != "" {
		t.Fatal("unexpected panic name")
	}
	for _, d := range []*x.DebugInfo{nil, {}} {
		if d.Register() != -1 || d.Pos() != token.NoPos || d.Name() != "" || d.FunctionName() != "" ||
			d.String() != "" || compiler.Object(d) != nil || compiler.DebugString(d) != "" {
			t.Fatal("nonempty metadata")
		}
		if v, x, ok := compiler.AsVar(d); ok || v != nil || x != nil {
			t.Fatal(v, x, ok)
		}
		if v, ok := compiler.AsFunc(d); ok || v != nil {
			t.Fatal(v, ok)
		}
	}
	for _, src := range []string{"x + f(2)", "items[index]", "pkg.Value", "[]int{1, 0X2A}"} {
		e, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		if got := compiler.DebugString(&x.DebugInfo{Expr: e}); got != src {
			t.Fatal(got)
		}
	}
}

func TestDebugSnapshots(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
 var G = 11
 func add(x int)int{return x+1}
 func run(n int)int{x:=n;p:=&x;*p+=2;return add(x+1)+G}
 `, nil))
	f := ixgotest.Bind(t, i, "run")
	var addr *int
	var values []int
	var direct bool
	var saved x.DebugInfo
	i.SetDebug(func(d x.DebugInfo) {
		if fr := f.Stack()[0]; fr != d {
			t.Fatal(fr, d)
		}
		if v, ok := compiler.AsFunc(&d); ok {
			if d.Register() != -1 {
				t.Fatal("direct function has no register")
			}
			direct = v.Name() == "add" && d.Name() == v.Name()
		}
		v, value, ok := compiler.AsVar(&d)
		if !ok {
			return
		}
		if d.Register() < 0 || d.Pos() == token.NoPos || d.FunctionName() == "" ||
			v != compiler.Object(&d) || v.Name() != d.Name() || compiler.DebugString(&d) != v.String() {
			t.Fatal(v, d)
		}
		if d.IsAddr {
			addr = value.(*int)
			return
		}
		if d.Name() == "n" {
			saved = d
		}
		values = append(values, value.(int))
	})
	if v := ixgotest.Call(t, f, x.Int(7)); v.Int() != 22 {
		t.Fatal(v)
	}
	if !direct || addr == nil || *addr != 7 || !reflect.DeepEqual(values, []int{7, 9, 10, 11}) {
		t.Fatal(addr, values, direct)
	}
	i.SetDebug(nil)
	ixgotest.Call(t, f, x.Int(42))
	if _, v, ok := compiler.AsVar(&saved); !ok || v != 7 {
		t.Fatal(saved)
	}
}

func TestDebugEntryPoints(t *testing.T) {
	p := ixgotest.Compile(t, `
func add(n int) int { return n+1 }
func unused(flag bool) bool { return flag }
func run(s string) int { return add(len(s)) }
`, nil)
	// Republish before asking for any Go declarations. This drops unused
	// and moves run ahead of add, changing both functions' operand offsets.
	data, err := x.MarshalEntryPoints(ixgotest.RoundTrip(t, p), "run")
	if err != nil {
		t.Fatal(err)
	}
	q, err := x.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, q)
	got := map[string]string{}
	i.SetDebug(func(d x.DebugInfo) {
		if v, _, ok := compiler.AsVar(&d); ok {
			got[v.Name()] = v.Type().String()
		}
	})
	ixgotest.Invoke(t, i, "run", x.String("abc"))
	if got["n"] != "int" || got["s"] != "string" {
		t.Fatalf("republished variable types: %v", got)
	}
}

func TestDebugClosureSnapshots(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `func run(n int)int{f:=func(x int)int{return n+x};return f(2)}`, nil))
	var cb func(int) int
	i.SetDebug(func(d x.DebugInfo) {
		if v, value, ok := compiler.AsVar(&d); ok && v.Name() == "f" {
			cb = value.(func(int) int)
		}
	})
	if v := ixgotest.Invoke(t, i, "run", x.Int(7)); v.Int() != 9 || cb == nil {
		t.Fatal(v)
	}
	i.SetDebug(nil)
	if got := cb(5); got != 12 {
		t.Fatal(got)
	}
}
