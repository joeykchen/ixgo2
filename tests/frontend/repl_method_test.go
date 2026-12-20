package frontend_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
)

func TestReplLateMethods(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup []string
		expr  string
	}{
		{"variable", []string{"type N int", "var v any=N(41)", "func (n N) M()int{return int(n)+1}"}, "v.(I).M()==42"},
		{"statement", []string{"type N int", "var v any", "v=N(41)", "func (n N) M()int{return int(n)+1}"}, "v.(I).M()==42"},
		{"pointer", []string{"type T struct{N int}", "t:=T{41}", "var v any=&t", "func (t *T) M()int{t.N++;return t.N}"}, "v.(I).M()==42 && t.N==42"},
		{"promotion", []string{"type N int", "type T struct{N}", "var v any", "v=T{41}", "func (n N) M()int{return int(n)+1}"}, "v.(I).M()==42"},
		{"override", []string{"type N int", "func(n N)M()int{return int(n)}", "type T struct{N}", "var v I=T{41}", "func (t T) M()int{return 42}"}, "v.M()==42"},
		{"closure", []string{"type N int", "var v any=N(41)", "get:=func()int{return v.(I).M()}", "func (n N) M()int{return int(n)+1}"}, "get()==42"},
		{"reflect function", []string{`import "reflect"`, "func add(n int)int{return n+1}", "var f reflect.Value", "f=reflect.ValueOf(add)", "var t=f.Type()"}, "t==f.Type() && t.NumIn()==1 && f.Call([]reflect.Value{reflect.ValueOf(41)})[0].Int()==42"},
		{"reflection", []string{"type N int", "var v any=N(41)", "func (n N) M()int{return int(n)+1}", `import "reflect"`}, "reflect.ValueOf(v).NumMethod()==1 && reflect.TypeOf(v).Name()==\"N\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := compiler.NewRepl(nil)
			for _, src := range append([]string{"type I interface{M()int}"}, tc.setup...) {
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
