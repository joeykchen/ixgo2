package image_test

import (
	"bytes"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestEntryCallbackSignatures(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Inner = func(int) int
 func Apply(f func(Inner) int) int { return f(func(x int) int { return x + 2 }) }
 func Make() func(func() int) int {
     return func(f func() int) int { return f() }
 }
 func Unused(f func(int) bool) {}
 `, nil)
	full := ixgotest.Marshal(t, p)
	dead := func(n int) bool { return n > 0 }
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		data, err := x.MarshalEntryPoints(prog, "Apply", "Make")
		if err != nil {
			t.Fatal(err)
		}
		q, err := x.LoadBytecode(data)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(full, ixgotest.Marshal(t, prog)) || !bytes.Equal(data, ixgotest.Marshal(t, q)) {
			t.Fatal("changed the source program or the loaded image")
		}
		if _, err := ixgotest.New(t, prog).BindCallback(dead); err != nil {
			t.Fatal("lost callback from open program", err)
		}
		i := ixgotest.New(t, q)
		if _, err := i.BindCallback(dead); err == nil {
			t.Error("retained signature from an unreachable function")
		}
		bind := func(fn any) x.Value {
			t.Helper()
			v, err := i.BindCallback(fn)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		outer := bind(func(f func(int) int) int { return f(40) })
		if got := ixgotest.Invoke(t, i, "Apply", outer).Int(); got != 42 {
			t.Fatal(got)
		}
		inner := bind(func(n int) int { return n + 1 })
		if got := ixgotest.Call(t, outer.Func(), inner).Int(); got != 41 {
			t.Fatal(got)
		}
		closure := ixgotest.Invoke(t, i, "Make").Func()
		if got := ixgotest.Call(t, closure, bind(func() int { return 43 })).Int(); got != 43 {
			t.Fatal(got)
		}
	}
}

func TestEntryCallbackFactory(t *testing.T) {
	p := ixgotest.Compile(t, `
 func Use(factory func() func()) { factory()() }
 func Discard(f func()) {}
 `, nil)
	data, err := x.MarshalEntryPoints(p, "Use")
	if err != nil {
		t.Fatal(err)
	}
	q, err := x.LoadBytecode(data)
	if err != nil || q.HasFunction("Discard") {
		t.Fatal("unexpected entry set", err)
	}
	i := ixgotest.New(t, q)
	calls := 0
	action := func() { calls++ }
	factory, err := i.BindCallback(func() func() { return action })
	if err != nil {
		t.Fatal(err)
	}
	ixgotest.Invoke(t, i, "Use", factory)
	// Discard registered the identity. The remaining factory still needs it.
	child, err := i.BindCallback(action)
	if err != nil {
		t.Fatal(err)
	}
	ixgotest.Call(t, child.Func())
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestUnusedCallbackFrame(t *testing.T) {
	h := x.Bindings{"inc": func(n int) int { return n + 1 }}
	p := ixgotest.Compile(t, `
 func Run(n int) int { return inc(n) }
 func Other(f func(func())) {}
 `, h)
	target := x.NewPublisher(x.PublicationHost{})
	target.Extensions = []x.ExtensionSpec{{PackagePath: "example.org/math", Bindings: h.Clone}}
	for _, tc := range []struct {
		entries []string
		frame   string
	}{{[]string{"Run", "Other"}, "slot"}, {[]string{"Run"}, "word"}} {
		target.Entries = tc.entries
		pub, err := x.Publish(p, target)
		if err != nil {
			t.Fatal(err)
		}
		p = pub.Linked
		if plan := p.ExplainPlan()[0]; plan.Frame != tc.frame {
			t.Errorf("%v: frame %q, want %q (%s)", tc.entries, plan.Frame, tc.frame, plan.SlotReason)
		}
		if got := ixgotest.Run(t, p, "Run", x.Int(41)).Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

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
