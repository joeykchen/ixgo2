package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestNativeValueWithUncalledMethods(t *testing.T) {
	// An encoder may adapt a value even if the script never dispatches
	// through any of its methods. Preserve this distinction after reload.
	b := x.Bindings{"adapted": x.HostFunc[func(any) bool](func(f x.CallFrame) {
		v, err := x.NativeValue(f.Any(0), func(any) (any, bool, error) {
			return "adapted", true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		f.SetBool(0, v == "adapted")
	})}
	p := ixgotest.Compile(t, `
	type Plain struct{ N int }
	type Item struct{ N int }
	func (Item) Mark() {}
	type List struct{ Item }
	type Mutable struct{ N int }
	func (*Mutable) Mark() {}
	func run() bool {
		return adapted(Item{}) && adapted(new(Item)) && adapted(List{}) &&
			!adapted(Plain{}) && !adapted(new(Plain)) &&
			!adapted(Mutable{}) && adapted(new(Mutable))
	}`, b)
	ixgotest.CheckRun(t, p)
	ixgotest.CheckRun(t, ixgotest.Rebind(t, p, b))
}

func TestAggregateBorrowAliases(t *testing.T) {
	type row = struct{ N int }
	ixgotest.CheckBoundString(t, `
	type Row struct{N int}
	func run() string {
		a := []Row{{39}}
		if !same(a,a) || a[0].N != 40 { return "slice" }
		m := map[string][]Row{"a":a}
		if !edit(m,m) || m["b"][0].N != 41 || a[0].N != 41 { return "map" }
		read(m, a)
		if &m["a"][0] != &a[0] || &m["b"][0] != &a[0] { return "detached" }
		if !update(&a,a) || a[0].N != 42 || m["a"][0].N != 42 { return "pointer" }
		return "ok"
	}`, x.Bindings{
		"same": func(a, b any) bool {
			a.([]row)[0].N++
			return b.([]row)[0].N == 40
		},
		"edit": func(a, b any) bool {
			m := a.(map[string][]row)
			m["b"] = m["a"]
			m["b"][0].N++
			return b.(map[string][]row)["b"][0].N == 41
		},
		"read": func(a, b any) bool { return true },
		"update": func(a, b any) bool {
			(*a.(*[]row))[0].N++
			return b.([]row)[0].N == 42
		},
	}, "ok")
}
