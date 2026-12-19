package language_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestBoolSlice(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Flag = bool
	func update(s []Flag) []bool {
		x := make([]bool, 2, 5)
		x[0] = !s[0]
		copy(x[1:], s)
		y := append(x, true)
		z := append(y, false, true)
		if len(x) != 2 || cap(z) != 5 || !x[:3][2] { panic("alias") }
		clear(z[1:3])
		p := &s[0]
		*p = x[0]
		if !*p || p != &s[:1][0] { panic("address") }
		var boxed any = z
		out := boxed.([]bool)
		return append(out[:3:3], []bool{1:true}...)
	}
	`, nil))
	input := []bool{false, true}
	got := ixgotest.Invoke(t, inst, "update", x.Bools(input))
	if !input[0] || got.Type() != "[]bool" || !slices.Equal(got.Bools(), []bool{true, false, false, false, true}) {
		t.Fatalf("update: %v, input %v", got, input)
	}
}

func TestBoolVariadic(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	func collect(xs ...bool) []bool { return xs }
	func first[T any](xs []T) T { return xs[0] }
	type Box[T any] struct{}
	func (Box[T]) wrap(v T) []T { return []T{v} }
	func run() bool {
		f := func(a ...bool) bool { return a == nil }
		if !f() || f([]bool{}...) || collect() != nil { return false }
		if first([]int{1}) != 1 || !first(Box[bool]{}.wrap(true)) { return false }
		var nils []bool
		var i any = nils
		if i == nil || i.([]bool) != nil || make([]bool,0) == nil { return false }
		n := 0
		for _, v := range collect(true,false,true) { if v { n++ } }
		return n == 2
	}
	`, nil))
	if !ixgotest.Invoke(t, inst, "run").Bool() {
		t.Fatal("literal, variadic, or nil semantics")
	}
	collect := ixgotest.Bind(t, inst, "collect")
	if vs := ixgotest.Call(t, collect).Interface().([]bool); vs != nil {
		t.Fatalf("got %#v; want nil", vs)
	}
	if vs := ixgotest.Call(t, collect, x.Bools([]bool{})).Bools(); vs == nil {
		t.Fatal("lost explicit empty slice")
	}
	if vs := ixgotest.Call(t, collect, x.Bool(true), x.Bool(false)).Bools(); !slices.Equal(vs, []bool{true, false}) {
		t.Fatalf("got %v", vs)
	}
	if _, err := collect.Call(x.Int(1)); err == nil {
		t.Fatal("accepted non-bool variadic element")
	}
}

func TestBoolSliceProcedure(t *testing.T) {
	var seen [][]bool
	proc := x.Procedure{Signature: reflect.TypeFor[func([]bool)](), Invoke: func(args ...any) {
		s := args[0].([]bool)
		seen = append(seen, s)
		if len(s) > 0 {
			s[0] = true
		}
	}}
	p := ixgotest.Compile(t, `func run() bool {
		s := []bool{false}
		save(nil)
		save(s)
		defer save([]bool{})
		return s[0]
	}`, x.Bindings{"save": proc})
	if !ixgotest.Run(t, p, "run").Bool() || !reflect.DeepEqual(seen, [][]bool{nil, {true}, {}}) {
		t.Fatalf("host got %#v", seen)
	}
}
