package host_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestExternalFunction(t *testing.T) {
	files := map[string]string{
		"host.go": `package task;type N = int;func Host(n N) (v int)`,
		"run.go": `package task
var start = Host(10)
func Run() int { f := Host; defer f(7); return start + f(20) }`,
	}
	for _, delta := range []int{1, 3} {
		var seen []int
		p, err := compiler.CompileFiles(files, x.Bindings{"Host": func(n int) int { seen = append(seen, n); return n + delta }})
		if err != nil || len(seen) != 0 {
			t.Fatalf("compile: %v, calls %v", err, seen)
		}
		inst := ixgotest.New(t, p)
		f := ixgotest.Bind(t, inst, "Run")
		f.Budget = 1
		v, err := f.Call()
		for n := 0; err == x.ErrBudget && n < 100; n++ {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != 30+2*delta {
			t.Fatalf("got %v, %v", v.Interface(), err)
		}
		if got := ixgotest.Invoke(t, inst, "Host", x.Int(21)).Int(); got != 21+delta || !slices.Equal(seen, []int{10, 20, 7, 21}) {
			t.Fatalf("Host(21) = %d, calls %v", got, seen)
		}
	}
}

func TestExternalRequiresDirectBinding(t *testing.T) {
	for _, tc := range []struct {
		src     string
		binding any
	}{
		{`func Host()`, nil},
		{`func Host()`, (func())(nil)},
		{`func Host()`, func(int) {}},
		{`func Host()`, x.Procedure{Signature: reflect.TypeFor[func()](), Invoke: func(...any) {}}},
		{`func Host(n int) int`, func(int) {}},
		{`type N int;func Host(n N) int`, func(n int) int { return n }},
		{`type N int;func (N) Host()`, func() {}},
		{`func Host[T any](T)`, func(int) {}},
	} {
		var hosts x.Bindings
		if tc.binding != nil {
			hosts = x.Bindings{"Host": tc.binding}
		}
		if _, err := compiler.Compile("bad.go", "package main;"+tc.src, hosts); err == nil {
			t.Errorf("accepted %s with %T", tc.src, tc.binding)
		}
	}
	if _, err := compiler.Compile("bad.go", "package main;func Missing();func Run()int{return 42}", nil); err == nil || !strings.Contains(err.Error(), "Missing") {
		t.Fatal(err)
	}
}
