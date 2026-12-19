package upstream

import (
	"go/constant"
	"go/token"
	"os"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/tools/go/ssa"
)

// The pinned release offers GetSymbol on Interp, the local suite on Compiler.
func symbolLookup(t *testing.T, ctx *ixgo.Context, src string) func(string) (ssa.Member, bool) {
	t.Helper()
	pkg, err := ctx.LoadFile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if makeCompiler := reflect.ValueOf(ctx).MethodByName("NewCompiler"); makeCompiler.IsValid() {
		c := makeCompiler.Call([]reflect.Value{reflect.ValueOf(pkg)})[0].Interface()
		return c.(interface {
			GetSymbol(string) (ssa.Member, bool)
		}).GetSymbol
	}
	ref, err := ixgo.NewInterp(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ref.UnsafeRelease)
	old := any(ref).(interface {
		GetSymbol(string) (ssa.Member, any, bool)
	})
	return func(key string) (ssa.Member, bool) { m, _, ok := old.GetSymbol(key); return m, ok }
}

func TestReplayQualifiedSymbols(t *testing.T) {
	src := symbolSource(t, "context_test.go", "TestInterpPublicAPI")
	get := symbolLookup(t, ixgo.NewContext(0), src)
	p, i := compileSymbols(t, "main.go", src)
	for _, name := range []string{"Add", "V", "C", "T", "main.Add", "missing.Add", "a.b.c", "missing"} {
		m, want := get(name)
		s, ok := p.GetSymbol(name)
		if ok != want || ok && (m.Name() != s.Name || m.Package().Pkg.Path() != s.PackagePath || m.Token() != s.Kind) {
			t.Fatal(name, m, want, s, ok)
		}
	}
	f, err := i.Bind("main.Add")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		got, err := invoke(f, budget, x.Int(2), x.Int(3))
		if err != nil || got.Int() != 5 {
			t.Fatal(got, err)
		}
	}
}
func TestReplayAmbiguousSymbols(t *testing.T) {
	const test = "TestCompilerGetSymbolAmbiguousPackage"
	src := symbolSource(t, "context_test.go", test)
	report := scanCorpus(t)
	ctx := ixgo.NewContext(0)
	h := x.Bindings{}
	var f replayFixture
	if err := f.attachImports(mainScript(t, report, "context_test.go", test), report, h); err != nil {
		t.Fatal(err)
	}
	for _, imp := range f.imports {
		if err := imp.register(ctx); err != nil {
			t.Fatal(err)
		}
	}
	get := symbolLookup(t, ctx, src)
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{"main.go": src}, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"shared.Value", "example.com/one.Value", "example.com/two.Value"} {
		m, want := get(key)
		s, ok := p.GetSymbol(key)
		c, have := p.Const(key)
		if want != (key != "shared.Value") || ok != want || ok != have || ok && (m.Package().Pkg.Path() != s.PackagePath || s.Name != "Value" || s.Kind != token.CONST || constant.Val(c) != int64(42)) {
			t.Fatal(key, m, want, s, c, ok)
		}
	}
}

func TestReplayInspectedPackage(t *testing.T) {
	const path = "example.com/inspect"
	srcs := scriptsFor(scanCorpus(t), "repl_test.go", inspectTest, "inspect")
	if len(srcs) == 0 && os.Getenv("IXGO_SUITE") != "local" {
		t.Skip("missing inspect fixture")
	}
	if len(srcs) != 1 {
		t.Fatal(len(srcs))
	}
	src := srcs[0]
	ctx := ixgo.NewContext(0)
	if err := ctx.AddImportFile(path, "inspect.go", src); err != nil {
		t.Fatal(err)
	}
	ctx.RegisterExternal(path+".Host", inspectHost)
	r := ixgo.NewRepl(ctx)
	if _, _, err := r.Eval(`import "example.com/inspect"`); err != nil {
		t.Fatal(err)
	}
	get := any(r).(interface {
		InspectSymbol(string) (ssa.Member, any, bool)
	}).InspectSymbol
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{"main.go": `package main;import _ "example.com/inspect"`}, x.Bindings{path: x.SourcePackage{"inspect.go": src}, path + ".Host": inspectHost})
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"inspect.Missing", "example.com/inspect.Answer", "inspect.Number", "inspect.Double", "inspect.Host", "inspect.Counter"} {
		m, value, found := get(key)
		s, ok := p.GetSymbol(key)
		if ok != found || ok && (s.Name != m.Name() || s.PackagePath != path || s.Kind != m.Token()) {
			t.Fatal(key, s, m, ok, found)
		}
		if !found {
			continue
		}
		switch want := value.(type) {
		case *int:
			addr, ok := i.GlobalAddr(key)
			if !ok || *addr.(*int) != *want {
				t.Fatal(key, addr, *want)
			}
			*addr.(*int)++
			*want++
			if got, ok := i.Global(path + "." + s.Name); !ok || got.Int() != *want {
				t.Fatal(key, got, *want)
			}
		case constant.Value:
			if got, ok := p.Const(key); !ok || constant.Val(got) != constant.Val(want) {
				t.Fatal(key, got, want)
			}
		case reflect.Type:
			if got, ok := p.Type(key); !ok || got.String() != want.String() {
				t.Fatal(key, got, want)
			}
		case func(int) int:
			for _, budget := range []int{1, limit} {
				got, err := instructionCall(t, i, budget, key, x.Int(21))
				if err != nil || got.Int() != want(21) {
					t.Fatal(key, got, err)
				}
			}
		default:
			t.Fatalf("%s %T", key, want)
		}
	}
}
