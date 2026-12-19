package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageCallbacks(t *testing.T) {
	const src = `func Visit(func(),func(int)int)
 func Hold()
 var n int
 func Run() int {
  Visit(func(){for range 20{n++}},func(v int)int{n+=v;return n})
  Hold()
  return n
 }`
	h := x.Bindings{
		"Visit": func(func(), func(int) int) { t.Fatal("captured original callback") },
		"Hold":  x.Await(func() <-chan struct{} { t.Fatal("captured original wait"); return nil }),
	}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, h))
	var opt compiler.Options
	for name, values := range map[string][]any{
		"Visit": {nil, func(func()) {}, (func(func(), func(int) int))(nil), func(func(int) int, func()) {}},
		"Hold":  {nil, x.Await(nil), func() {}, func() <-chan struct{} { return nil }},
	} {
		old := h[name]
		for _, bad := range values {
			h[name] = bad
			if q, e := opt.LoadBytecode(data, h); q != nil || e == nil {
				t.Fatalf("accepted %s: %T", name, bad)
			}
		}
		h[name] = old
	}
	for _, budget := range []int{x.DefaultBudget, 1} {
		gate := make(chan struct{})
		starts, calls := 0, 0
		h["Hold"] = x.Await(func() <-chan struct{} { starts++; return gate })
		h["Visit"] = func(a func(), b func(int) int) {
			calls++
			a()
			if got := b(22); got != 42 {
				t.Fatal(got)
			}
		}
		q, err := opt.LoadBytecode(data, h)
		if err != nil {
			t.Fatal(err)
		}
		run := ixgotest.Func(t, q, "Run")
		run.Budget = budget
		resume := func(v x.Value, err error) (x.Value, error) {
			for step := 0; step < 500 && err == x.ErrBudget; step++ {
				v, err = run.Resume()
			}
			return v, err
		}
		if _, err := resume(run.Call()); err != x.ErrWouldBlock || starts != 1 || calls != 1 {
			t.Fatal(err, starts, calls)
		}
		close(gate)
		if got, err := resume(run.Resume()); err != nil || got.Int() != 42 || starts != 1 || calls != 1 {
			t.Fatal(got, err, starts, calls)
		}
		data = ixgotest.Marshal(t, q)
	}
}

func TestImageCallbackPackages(t *testing.T) {
	const src = `import "pkg"
 func Visit(func())
 func Run()int{n:=0;Visit(func(){n++});pkg.Visit(func(){n+=10});return n}`
	fn := func(func()) {}
	h := x.Bindings{"Visit": fn, "pkg.Visit": fn, "pkg": x.SourcePackage{"a.go": "package pkg;func Visit(func())"}}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, h))
	h = x.Bindings{"Visit": func(f func()) { f() }, "pkg.Visit": func(f func()) { f(); f() }}
	p, err := (x.LoadOptions{}).LoadBytecode(data, h)
	if err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Run(t, p, "Run").Int(); got != 21 {
		t.Fatal(got)
	}
}
