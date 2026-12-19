package host_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScalarVariables(t *testing.T) {
	for _, want := range []any{
		int(42), int8(42), int16(42), int32(42), int64(42),
		uint(42), uint8(42), uint16(42), uint32(42), uint64(42), uintptr(42),
		float32(42), float64(42), complex64(42), complex128(42),
	} {
		typ := reflect.TypeOf(want)
		t.Run(typ.Name(), func(t *testing.T) {
			addr := reflect.New(typ)
			b := x.Bindings{"host.G": addr.Interface()}
			p := ixgotest.Compile(t, `import "host"
			func run() bool {
				var ptr *`+typ.Name()+` = &host.G
				host.G = 40
				*ptr += 2
				return host.G == 42
			}`, b)
			check := func(p *x.Program, ptr reflect.Value) {
				t.Helper()
				if !ixgotest.Run(t, p, "run").Bool() || ptr.Elem().Interface() != want {
					t.Fatalf("host.G = %v, want %v", ptr.Elem(), want)
				}
			}
			check(p, addr)
			image := ixgotest.Marshal(t, p)
			next := reflect.New(typ)
			b["host.G"] = next.Interface()
			q, err := (x.LoadOptions{}).LoadBytecode(image, b)
			if err != nil {
				t.Fatal(err)
			}
			check(q, next)
		})
	}
}

func TestScalarVariableTypes(t *testing.T) {
	type Counter int64
	type Address *int64
	for _, invalid := range []any{(*int64)(nil), new(Counter), Address(new(int64)), new(any), new(error)} {
		if _, err := compiler.Compile("main.go", "package main", x.Bindings{"g": invalid}); err == nil {
			t.Errorf("accepted %T", invalid)
		}
	}
}
