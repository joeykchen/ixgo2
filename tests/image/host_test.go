package image_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageDirectHosts(t *testing.T) {
	const src = `package main
 import("math"; "path/filepath"; "strings")
 func wrap(f func()int)int{return f()}
 func Run()int{return 10*A()+wrap(B)+B()}
 func Standard()string{return strings.Join([]string{strings.ToUpper(filepath.Base("dir/o")), "K"}, "")}
 func Triple()int{return sum(1,2,3)}
 func Square(x float64)float64{return math.Sqrt(x)}
 `
	hosts := func(a, b int) x.Bindings {
		f := func(n int) func() int { return func() int { return n } }
		return x.Bindings{"A": f(a), "B": f(b), "sum": func(i, j, k int) int { return i + j + k }}
	}
	p, err := compiler.Compile("direct.go", src, hosts(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	for _, invalid := range []any{nil, (func() int)(nil), func(int) int { return 1 }, func() bool { return true }} {
		h := hosts(3, 5)
		h["B"] = invalid
		if q, e := (x.LoadOptions{}).LoadBytecode(data, h); e == nil || q != nil {
			t.Fatal("invalid binding", invalid)
		}
	}
	for _, n := range []int{3, 6} {
		bindings := hosts(n, 5)
		q, e := (x.LoadOptions{}).LoadBytecode(data, bindings)
		if e != nil {
			t.Fatal(e)
		}
		clear(bindings)
		i := ixgotest.New(t, q)
		if got := ixgotest.Invoke(t, i, "Run").Int(); got != 10*n+10 {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, i, "Standard").Text(); got != "OK" {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, i, "Triple").Int(); got != 6 {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, i, "Square", x.Float(4)).Float(); got != 2 {
			t.Fatal(got)
		}
		data = ixgotest.Marshal(t, q)
	}
	if got := ixgotest.Run(t, p, "Run").Int(); got != 14 {
		t.Fatal(got)
	}
}

func TestImageEntryPoints(t *testing.T) {
	const source = `package main
 var value int
 func init(){value=base()}
 func unused()int{return removed()}
 type counter int
 func(c counter) Add(n int)int{return int(c)+n}
 func compute(v interface{Add(int)int})int{return v.Add(1)}
 func main(){defer finish();go func(){}();value=compute(counter(value))}
 func finish(){value++}
 func Run()int{
  main()
  return apply(func()int{return value})
 }`
	b := x.Bindings{
		"base": func() int { return 39 }, "removed": func() int { return -1 },
		"apply": x.HostFunc[func(func() int) int](func(f x.CallFrame) { f.SetInt(0, f.Callback(0)()[0].Int()+1) }),
	}
	p, err := compiler.Compile("entries.go", source, b)
	if err != nil {
		t.Fatal(err)
	}
	all := ixgotest.Marshal(t, p)
	for _, names := range [][]string{nil, {"Run", "typo"}} {
		if _, err := x.MarshalEntryPoints(p, names...); err == nil {
			t.Fatal("accepted invalid roots", names)
		}
	}
	data, err := x.MarshalEntryPoints(p, "Run", "Run")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) >= len(all) || !bytes.Equal(all, ixgotest.Marshal(t, p)) {
		t.Fatal("expected smaller image without modifying the source program")
	}
	names, err := x.BytecodeImports(data)
	if err != nil || !slices.Equal(names, []string{"apply", "base"}) {
		t.Fatal(names, err)
	}
	delete(b, "removed")
	q, err := (x.LoadOptions{}).LoadBytecode(data, b)
	if err != nil {
		t.Fatal(err)
	}
	if q.HasFunction("unused") || !q.HasFunction("Run") || !p.HasFunction("unused") {
		t.Fatal("incorrect retained names")
	}
	for _, prog := range []*x.Program{p, q} {
		if got := ixgotest.Run(t, prog, "Run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

func TestRepeatedScalarSites(t *testing.T) {
	bindings := x.Bindings{"inc": func(n int) int { return n + 1 }, "twice": func(n int) int { return 2 * n }}
	p := ixgotest.Compile(t, `func run(a,b int) int { return inc(a) + 10*twice(b) + 100*inc(a+b) }`, bindings)
	data := ixgotest.Marshal(t, p)
	for _, delta := range []int{1, 5} {
		bindings["inc"] = func(n int) int { return n + delta }
		q, err := (x.LoadOptions{}).LoadBytecode(data, bindings)
		if err != nil {
			t.Fatal(err)
		}
		// Matching signatures must preserve each function and its input registers.
		if got := ixgotest.Run(t, q, "run", x.Int(2), x.Int(3)).Int(); got != 562+101*delta {
			t.Fatal(got)
		}
	}
	bindings["twice"] = func(v float64) float64 { return 2 * v }
	if _, err := (x.LoadOptions{}).LoadBytecode(data, bindings); err == nil {
		t.Fatal("accepted a different Go type at the second site")
	}
}
