package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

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
