package host_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScalarReentry(t *testing.T) {
	const src = `package time
 type Weekday int
 var Saved any
 func Source()Weekday{return 2}
 func Box()any{return Weekday(2)}
 func Check(v any)bool{d,ok:=v.(Weekday);return ok&&d==2}
 func Equal(v any)bool{return v==Weekday(2)}
 func Variadic(v ...any)bool{return Check(v[0])}
 func Echo(v ...any)any{return v[0]}
 func Native()bool{return Variadic(Source())}
 func Global()bool{return Check(Saved)}
 `
	opt := compiler.Options{ScalarType: func(string, string, reflect.Type) reflect.Type { return reflect.TypeFor[time.Weekday]() }}
	p, e := opt.CompileFiles(map[string]string{"time.go": src}, nil)
	if e != nil {
		t.Fatal(e)
	}
	i := ixgotest.New(t, p)
	input := ixgotest.Invoke(t, i, "Source")
	boxed := ixgotest.Invoke(t, i, "Box")
	native := x.Any(input.Interface())
	if !ixgotest.Invoke(t, i, "Native").Bool() {
		t.Fatal("script round trip")
	}
	for _, v := range []x.Value{input, boxed, native, x.Anys([]any{time.Tuesday})} {
		if !ixgotest.Invoke(t, i, "Variadic", v).Bool() {
			t.Fatalf("lost %s in variadic call", v.Type())
		}
		if got := ixgotest.Invoke(t, i, "Echo", v).Interface(); got != time.Tuesday {
			t.Fatalf("%s returned %T(%v)", v.Type(), got, got)
		}
	}
	if !ixgotest.Invoke(t, i, "Equal", native).Bool() {
		t.Fatal("concrete host value lost its identity")
	}
	if e := i.SetGlobal("Saved", native); e != nil {
		t.Fatal(e)
	}
	if !ixgotest.Invoke(t, i, "Global").Bool() {
		t.Fatal("global lost its identity")
	}
	if _, e := ixgotest.Bind(t, i, "Check").Call(input); e == nil {
		t.Error("fixed any parameter still requires explicit boxing")
	}
	for _, v := range []x.Value{x.Any(int(2)), x.Any(time.Month(2)), x.Any(nil), x.Any((*time.Weekday)(nil))} {
		if ixgotest.Invoke(t, i, "Check", v).Bool() {
			t.Fatalf("accepted %T", v.Interface())
		}
	}
	j := ixgotest.New(t, p)
	if ixgotest.Invoke(t, j, "Check", boxed).Bool() {
		t.Fatal("accepted a foreign script box")
	}
	plain, e := compiler.Compile("time.go", src, nil)
	if e != nil {
		t.Fatal(e)
	}
	if ixgotest.Run(t, plain, "Variadic", input).Bool() {
		t.Fatal("unbound program inherited another program's binding")
	}
}
func TestScalarReentryDispatch(t *testing.T) {
	makeInstance := func(delta string) *x.Instance {
		opt := compiler.Options{ScalarType: func(string, string, reflect.Type) reflect.Type { return reflect.TypeFor[time.Weekday]() }}
		p, e := opt.CompileFiles(map[string]string{"time.go": `package time
   type Weekday int
   func (d Weekday) Value()int{return int(d)+` + delta + `}
   func Source()Weekday{return 2}
   func Call(v ...any)int{return v[0].(interface{Value()int}).Value()}`}, nil)
		if e != nil {
			t.Fatal(e)
		}
		return ixgotest.New(t, p)
	}
	a, b := makeInstance("10"), makeInstance("20")
	v := ixgotest.Invoke(t, a, "Source")
	for _, arg := range []x.Value{v, x.Any(v.Interface())} {
		if got := ixgotest.Invoke(t, a, "Call", arg).Int(); got != 12 {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, b, "Call", arg).Int(); got != 22 {
			t.Fatal(got)
		}
	}
}
