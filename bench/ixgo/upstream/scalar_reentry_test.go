package upstream

import (
	"math"
	"reflect"
	"testing"

	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScalarReentryComplex(t *testing.T) {
	opt := compiler.Options{ScalarType: reflectx.NamedTypeOf}
	var v x.Value
	p, e := opt.CompileFiles(map[string]string{"m.go": `package main
 type Complex complex128
 func Get(a,b float64)Complex{return Complex(complex(a,b))}
 func Reenter(z Complex)complex128{return complex128(z)}
 func Plain(z complex128)complex128{return z}
 func Direct()Complex
 func Pass()func(Complex)Complex{return func(z Complex)Complex{return z}}
 func Ptr(z *complex128)Complex{return Complex(*z)}
 func Box(z Complex)any{return z}
 func Unbox(z ...any)Complex{return z[0].(Complex)}
 func Is(z any)bool{_,ok:=z.(Complex);return ok}
 `}, x.Bindings{"Direct": x.DirectFunc(func(x.FunctionCall) x.Value { return v })})
	if e != nil {
		t.Fatal(e)
	}
	i, e := p.New()
	if e != nil {
		t.Fatal(e)
	}
	run := func(n string, args ...x.Value) x.Value {
		f, e := i.Bind(n)
		if e != nil {
			t.Fatal(e)
		}
		y, e := f.Call(args...)
		if e != nil {
			t.Fatal(e)
		}
		return y
	}
	foreign := reflectx.NamedTypeOf("main", "Complex", reflect.TypeFor[complex128]())
	if run("Is", x.Any(reflect.Zero(foreign).Interface())).Bool() {
		t.Fatal("matched by spelling only")
	}
	for _, z := range []complex128{complex(1, 2), complex(1e-132, 2e108), complex(math.Copysign(0, -1), math.Copysign(0, -1))} {
		v = run("Get", x.Float(real(z)), x.Float(imag(z)))
		cb := run("Pass").Func()
		y, e := cb.Call(v)
		if e != nil {
			t.Fatal(e)
		}
		for n, v := range map[string]x.Value{
			"Get": v, "Reenter": run("Reenter", v), "Plain": run("Plain", v),
			"Direct": run("Direct"), "Call": y, "Ptr": run("Ptr", x.Pointer(&z)),
			"Box": run("Box", v), "Unbox": run("Unbox", v),
			"Host": run("Unbox", x.Any(v.Interface())),
		} {
			rt := reflect.ValueOf(v.Interface())
			got := rt.Complex()
			if math.Float64bits(real(got)) != math.Float64bits(real(z)) || math.Float64bits(imag(got)) != math.Float64bits(imag(z)) {
				t.Errorf("%s %v != %v", n, got, z)
			}
			named := rt.Type().Name() == "Complex"
			if named != (n != "Reenter" && n != "Plain") {
				t.Errorf("%s %v", n, rt.Type())
			}
		}
	}
}
