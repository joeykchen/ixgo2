package frontend_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplTypeIdentity(t *testing.T) {
	bindings := x.Bindings{
		"test/a": x.SourcePackage{"a.go": "package sample; type T int"},
		"test/b": x.SourcePackage{"b.go": "package sample; type T int"},
	}
	for _, tc := range []struct {
		name  string
		setup []string
		expr  string
	}{
		{"assert", []string{"type N int", "var a any=N(42)"}, "int(a.(N))==42"},
		{"map", []string{"type N int", "var values=map[any]int{N(3):42}", `import "time"`, "type Alias = N"}, "values[Alias(3)]==42"},
		{"method", []string{"type N int", "func(n N) M(x N) int{return int(n+x)}", "type I interface{M(N)int}", "var a I=N(41)", `import "time"`}, "a.M(1)==42"},
		{"interface", []string{"type N int", "func(n N) M()int{return int(n)}", "var a any=N(42)", "type I interface{M()int}"}, "a.(I).M()==42"},
		{"signature", []string{"type N int", "func(n N) M(x N)int{return int(n+x)}", "var a any=N(42)", "type I interface{M(int)int}", "func check()bool{_,ok:=a.(I);return ok}"}, "!check()"},
		{"record", []string{"type T struct{ N int }", "var a any=T{42}"}, "a==any(T{42})"},
		{"structural", []string{"type Alias = int", "var a any=struct{ N Alias }{42}"}, "a==any(struct{N int}{42}) && a!=any(struct{M int}{42})"},
		{"packages", []string{`import a "test/a"`, "var v any=a.T(2)", `import b "test/b"`}, "v==any(a.T(2)) && v!=any(b.T(2))"},
		{"local", []string{"func A()any{type T int;return T(2)}", "func B()any{type T int;return T(2)}", "v:=A()", `import "time"`}, "v==A() && v!=B()"},
		{"statement", []string{"var a,b any", "{type T int; a=T(2)}", "{type T int; b=T(2)}"}, "a!=b"},
		{"generic", []string{"func A[T any]()any{type Local int;return Local(2)}", "v:=A[int]()"}, "v==A[int]() && v!=A[string]()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := compiler.NewRepl(bindings)
			for _, src := range tc.setup {
				if _, _, err := r.Eval(src); err != nil {
					t.Fatalf("Eval(%q): %v", src, err)
				}
			}
			if _, v, err := r.Eval(tc.expr); err != nil || fmt.Sprint(v) != "[true bool]" {
				t.Fatalf("Eval(%q) = %v %v, want true", tc.expr, v, err)
			}
		})
	}
}

func TestReplFailedInitializerTypes(t *testing.T) {
	r := compiler.NewRepl(nil)
	if _, _, err := r.Eval("type Earlier int; var old, kept, boxed any"); err != nil {
		t.Fatal(err)
	}
	// Both the old and the new type are first boxed during initialization.
	// The writes survive, but N's name is available for a fresh declaration.
	if _, _, err := r.Eval("type N int; func init(){old=N(42); boxed=[]N{1}; kept=Earlier(3); panic(1)}"); err == nil {
		t.Fatal("expected initialization failure")
	}
	if _, _, err := r.Eval(`type N string
    func check() bool {
        _, scalar := old.(N)
        _, slice := boxed.([]N)
        return old!=nil && boxed!=nil && !scalar && !slice && kept==Earlier(3)
    }`); err != nil {
		t.Fatal(err)
	}
	if _, v, err := r.Eval("check()"); err != nil || fmt.Sprint(v) != "[true bool]" {
		t.Fatalf("check() = %v, %v", v, err)
	}
}

func TestReplFailedInitializerMethods(t *testing.T) {
	r := compiler.NewRepl(nil)
	eval := func(input string) []any {
		t.Helper()
		_, v, err := r.Eval(input)
		if err != nil {
			t.Fatalf("Eval(%q): %v", input, err)
		}
		return v
	}
	eval(`import "reflect"`)
	eval("type Earlier int; var kept any; var saved reflect.Type")
	if _, _, err := r.Eval(`func (Earlier) Ghost() int {return 0}
func init(){kept=Earlier(42);saved=reflect.TypeOf(kept);panic(1)}`); err == nil {
		t.Fatal("expected failed initialization")
	}
	eval(`type Ghost interface{ Ghost() int }
type Real interface{ Real() int }
func (n Earlier) Real() int{return int(n)}
func oldMethod() bool {_, ok := kept.(Ghost); return ok}
func newMethod() bool {_, ok := kept.(Real); return ok}`)
	for _, expr := range []string{"!oldMethod()", "newMethod()", "saved==reflect.TypeOf(kept)", "saved==reflect.TypeOf(Earlier(42))"} {
		if got := eval(expr); fmt.Sprint(got) != "[true bool]" {
			t.Errorf("%s = %v", expr, got)
		}
	}
}

func TestReplMethodPublication(t *testing.T) {
	for _, typ := range []struct{ decl, recv, value string }{
		{"N int", "N", "N(2)"},
		{"N[T any] int", "N[T]", "N[int](2)"},
	} {
		for _, fail := range []bool{true, false} {
			r := compiler.NewRepl(nil)
			start := "type " + typ.decl + `; var x any
type I interface{ Value() int }
func Check() bool { _, ok:=x.(I); return ok }`
			if _, _, err := r.Eval(start); err != nil {
				t.Fatal(err)
			}
			check, err := r.Instance().Bind("Check")
			if err != nil {
				t.Fatal(err)
			}
			src := fmt.Sprintf("func (%s) Value() int{return 42};func init(){x=%s;if %t {panic(1)}}", typ.recv, typ.value, fail)
			if _, _, err := r.Eval(src); (err != nil) != fail {
				t.Fatalf("%s: %v", src, err)
			}
			if got, err := check.Call(); err != nil || got.Bool() != !fail {
				t.Errorf("%s: bound Check returned %v, %v", src, got, err)
			}
			if _, got, err := r.Eval("Check()"); err != nil || len(got) != 2 || got[0] != !fail {
				t.Errorf("%s: Eval returned %v, %v", src, got, err)
			}
		}
	}
}

func TestReplInterruptedTypes(t *testing.T) {
	r := compiler.NewRepl(nil)
	if _, _, err := r.Eval(`type E int;var x any;type I interface{Ghost() int}
func Check()bool{_,ok:=x.(I);return ok}`); err != nil {
		t.Fatal(err)
	}
	before := r.Program()
	r.Instance().SetDebug(func(info x.DebugInfo) {
		if info.Function == "Stop" {
			if r.Program() != before {
				t.Error("exposed candidate program to observer")
			}
			panic("interrupt")
		}
	})
	func() {
		defer func() {
			if got := recover(); got != "interrupt" {
				t.Fatalf("unexpected interruption: %v", got)
			}
		}()
		r.Eval(`func(E) Ghost() int{return 1};func Stop(){};func init(){x=E(42);Stop()}`)
	}()
	r.Instance().SetDebug(nil)
	if _, got, err := r.Eval("!Check() && x==E(42)"); err != nil || len(got) != 2 || got[0] != true {
		t.Fatalf("escaped type after interruption: %v, %v", got, err)
	}
}
