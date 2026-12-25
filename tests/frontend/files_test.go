package frontend_test

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestCompileFiles(t *testing.T) {
	files := map[string]string{
		"b.go": `package arithmetic
            import m "math"
            var input = 3
            func init() { total += 2 }
            func helper() int {return int(m.Abs(-float64(input))) + 1}
        `,
		"a.go": `package arithmetic
            import "math"
            var total = helper()
            func init() { total *= 10 }
            func Result() int { return int(math.Abs(float64(total))) }
            func Oops() int { return total / (input-3) }
        `,
	}
	p, err := compiler.CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	if v := ixgotest.Invoke(t, i, "Result"); v.Int() != 42 {
		t.Fatal(v)
	}
	if _, err := ixgotest.Bind(t, i, "Oops").Call(); err == nil || !strings.Contains(err.Error(), "a.go:6:") {
		t.Fatal(err)
	}
	if err := i.SetGlobal("total", x.Int(0)); err != nil {
		t.Fatal(err)
	}
	if v := ixgotest.Run(t, p, "Result"); v.Int() != 42 {
		t.Fatal(v)
	}
}

func TestCompileFilesRejectsInvalidPackage(t *testing.T) {
	for _, files := range []map[string]string{
		nil,
		{"a.go": "package a", "b.go": "package b"},
		{"a.go": "package a; var n int", "b.go": "package a; var n int"},
		{"a.go": "package a; import \"math\"; var n=math.Pi", "b.go": "package a; var m=math.E"},
		{"a.go": "package a", "b.go": "package a; func bad("},
	} {
		if _, err := compiler.CompileFiles(files, nil); err == nil {
			t.Fatalf("accepted %v", files)
		}
	}
}

func TestInitBudget(t *testing.T) {
	p := ixgotest.Compile(t, `func init(){}; func init(){}; func run(){}`, nil)
	if i, err := p.NewWithConfig(x.InstanceConfig{InitBudget: -1}); err == nil || i != nil {
		t.Fatalf("negative budget returned %v, %v", i, err)
	}
	// Each empty initializer gets its own return instruction.
	i, err := p.NewWithConfig(x.InstanceConfig{InitBudget: 1})
	if err != nil {
		t.Fatal(err)
	}
	if budget := ixgotest.Bind(t, i, "run").Budget; budget != x.DefaultBudget {
		t.Fatalf("bound function inherited init budget %d", budget)
	}
}

func TestSourcePackages(t *testing.T) {
	hosts := x.Bindings{
		"domain.test/lib-v1": x.SourcePackage{
			"z.go": `package base; func init(){ N++ }`,
			"a.go": `package base; import "math"; var N=int(math.Abs(-2));func init(){ N*=10 }
 type State struct{X int}; func(s *State)Inc(){s.X++}
 var S State; var A [3]int; func Id[T any](v T)T{return v}`,
		},
		"mid":    x.SourcePackage{"mid.go": `package mid; import "domain.test/lib-v1";var N=base.N;func init(){base.N++};func Get()int{return base.Id(base.N)}`},
		"unused": x.SourcePackage{"bad.go": "file intentionally not loaded"},
	}
	p := ixgotest.Compile(t, `
 import("mid"; "domain.test/lib-v1")
 var N=mid.Get()
 func init(){N+=mid.N}
 func run()int{
  ref:=&base.N
  base.N,base.A[1]=30,4
  *ref+=base.A[1]
  base.S.Inc()
  return N*100+base.N+base.S.X
 }`, hosts)
	for range 2 {
		i := ixgotest.New(t, p)
		if _, ok := i.Global("S"); ok {
			t.Fatal("imported global visible")
		}
		if _, err := i.Bind("Get"); err == nil {
			t.Fatal("imported function visible")
		}
		if got := ixgotest.Invoke(t, i, "run").Int(); got != 4335 {
			t.Fatal(got)
		}
	}
	if _, ok := hosts["mid"].(x.SourcePackage); !ok {
		t.Fatal("changed supplied package table")
	}
}

func TestSourcePackageChecks(t *testing.T) {
	for _, tc := range []struct{ pkg, src, reason string }{
		{"a", `package a; import _ "b"`, "cycle"},
		{"a", `package a; var X=missing`, "a/lib.go"},
		{"sync/atomic", `package atomic`, "reserved"},
	} {
		_, err := compiler.Compile("main.go", `package main; import _ "`+tc.pkg+`"`, x.Bindings{tc.pkg: x.SourcePackage{"lib.go": tc.src}, "b": x.SourcePackage{"b.go": `package b;import _ "a"`}})
		if err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("expected %s, got %v", tc.reason, err)
		}
	}
	p := ixgotest.Compile(t, `import _ "a"`, x.Bindings{"a": x.SourcePackage{"a.go": `package a;func init(){for {}}`}})
	if _, err := p.NewWithConfig(x.InstanceConfig{InitBudget: 100}); err == nil {
		t.Fatal("imported init escaped budget")
	}
}

func TestSourceInitOrder(t *testing.T) {
	p := ixgotest.Compile(t, `import(_ "a";_ "b";"z")
 func order()string{return z.S}`, x.Bindings{
		"a":     x.SourcePackage{"a.go": `package a; import "z"; func init(){z.S+="a"}`},
		"b":     x.SourcePackage{"b.go": `package b; import "trace"; func init(){trace.S+="b"}`},
		"z":     x.SourcePackage{"z.go": `package z; import "trace";var S=trace.S+"z"`},
		"trace": x.SourcePackage{"t.go": `package trace;var S string`},
	})
	if got := ixgotest.Run(t, p, "order").Text(); got != "bza" {
		t.Fatal(got)
	}
}

func TestPackageExtensions(t *testing.T) {
	p := ixgotest.Compile(t, `import "fmt"
 func run()string{return fmt.Wrap(fmt.Sprint(42))}`, x.Bindings{"fmt": x.SourcePackage{
		"a.go": `package fmt;import "fmt";func Wrap(n string)string{N++;return fmt.Sprint(n,"/",N)}`,
		"b.go": `package fmt;var N=1`,
	}})
	for range 2 {
		if got := ixgotest.Run(t, p, "run").Text(); got != "42/2" {
			t.Fatal(got)
		}
	}
	for _, src := range []string{`package fmt;func Sprint(){}`, `package another`} {
		if _, err := compiler.Compile("m.go", `package main;import _ "fmt"`, x.Bindings{"fmt": x.SourcePackage{"e.go": src}}); err == nil {
			t.Fatal("allowed invalid extension")
		}
	}
}

// A source package and a loaded package import the same native package.
// Each build must consume its own overrides and resolve each import once.
func TestSharedPackageBindings(t *testing.T) {
	source := map[string]string{"main.go": `package main
import ("left"; "right")
func offset() int {return 0}
func run() int {return left.Read()+right.Read()+offset()}`}
	bindings := x.Bindings{
		"left":       x.SourcePackage{"left.go": `package left; import _ "math"; func Read() int { return 0 }`},
		"left.Read":  func() int { return 10 },
		"right.Read": func() int { return 30 },
		"offset":     func() int { return 2 },
	}
	for range 2 {
		calls := map[string]int{}
		opt := compiler.Options{ImportSource: func(name string) (x.SourcePackage, fs.FS, error) {
			calls[name]++
			if name == "right" {
				return x.SourcePackage{"right.go": `package right; import _ "math"; func Read() int {return 0}`}, nil, nil
			}
			return nil, nil, nil
		}}
		p, err := opt.CompileFiles(source, bindings)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Run(t, p, "run").Int(); got != 42 {
			t.Fatal(got)
		}
		if calls["math"] != 1 || calls["left"] != 0 || calls["right"] != 1 || len(bindings) != 4 {
			t.Fatalf("lookups %v, bindings %d", calls, len(bindings))
		}
	}
}
