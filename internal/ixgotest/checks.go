package ixgotest

import (
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func check[T comparable](t testing.TB, i *x.Instance, name string, budget, limit int, read func(x.Value) T, want T) {
	t.Helper()
	f := Bind(t, i, name)
	f.Budget = budget
	v, err := f.Call()
	for n := 0; err == x.ErrBudget && n < limit; n++ {
		v, err = f.Resume()
	}
	if err != nil || read(v) != want {
		t.Fatalf("%s budget=%d: got %v, %v, want %v", name, budget, v, err, want)
	}
}

// CheckScheduled calls run on a fresh instance for each instruction budget.
func CheckScheduled(t testing.TB, p *x.Program, want any) {
	t.Helper()
	for _, budget := range []int{1, 7, 64, 100000} {
		check(t, New(t, p), "run", budget, 200000, x.Value.Interface, want)
	}
}

// CheckRoundTrip repeats the budget sweep after a bytecode round trip.
func CheckRoundTrip(t testing.TB, p *x.Program, want any) {
	t.Helper()
	CheckScheduled(t, p, want)
	CheckScheduled(t, RoundTrip(t, p), want)
}

// CheckRun expects run to return true in both single-step and normal execution.
func CheckRun(t testing.TB, p *x.Program) {
	t.Helper()
	for _, budget := range []int{1, x.DefaultBudget} {
		check(t, New(t, p), "run", budget, 1000, x.Value.Bool, true)
	}
}

// CheckPredicates runs named predicates in order on the same instance per budget.
func CheckPredicates(t testing.TB, p *x.Program, names ...string) {
	t.Helper()
	for _, budget := range []int{1, 7, x.DefaultBudget} {
		i := New(t, p)
		for _, name := range names {
			check(t, i, name, budget, 10000, x.Value.Bool, true)
		}
	}
}

// CheckBoundString single-steps run before and after reloading the host bindings.
func CheckBoundString(t testing.TB, src string, b x.Bindings, want string) {
	t.Helper()
	p := Compile(t, src, b)
	check(t, New(t, p), "run", 1, 500, x.Value.Text, want)
	q := Rebind(t, p, b)
	check(t, New(t, q), "run", 1, 500, x.Value.Text, want)
}
