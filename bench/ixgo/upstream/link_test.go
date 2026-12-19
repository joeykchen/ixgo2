package upstream

import (
	"go/ast"
	"go/parser"
	"os"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/load"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const (
	bindingHost = "ixgo.test/bytecode.binding"
	linkHost    = "ixgo.test/linkhost"
)

func capture(n int) func() int { return func() int { return n } }

func registerGlobals(path, name string, g int, funcs map[string]reflect.Value) {
	ixgo.RegisterPackage(&ixgo.Package{Path: path, Name: name, Funcs: funcs, Vars: map[string]reflect.Value{"G": reflect.ValueOf(&g)}})
}
func registerCaptures(a, b, g int) {
	registerGlobals(bindingHost, "binding", g, map[string]reflect.Value{"A": reflect.ValueOf(capture(a)), "B": reflect.ValueOf(capture(b))})
}
func bindCaptures(hosts ixgo2.Bindings, a, b, g int) {
	override := 42
	hosts[bindingHost] = ixgo2.SourcePackage{"binding.go": "package binding"}
	hosts[bindingHost+".A"], hosts[bindingHost+".B"] = capture(a), capture(b)
	hosts[bindingHost+".G"] = ixgo2.LinkBinding{Default: &g, Target: &override}
}
func init() {
	registerCaptures(1, 2, 10)
	registerGlobals(linkHost, "linkhost", 10, map[string]reflect.Value{"A": reflect.ValueOf(capture(1))})
}

func registerLinkedHost(ctx *ixgo.Context, v, a int) {
	ctx.RegisterExternal(linkHost+".G", &v)
	ctx.RegisterExternal(linkHost+".A", capture(a))
}
func bindLinkedHost(hosts ixgo2.Bindings, v, a int) {
	n := 10
	hosts[linkHost+".G"] = ixgo2.LinkBinding{Default: &n, Target: &v}
	hosts[linkHost+".A"] = ixgo2.LinkBinding{Default: capture(1), Target: capture(a)}
}

func TestReplayLinkedHosts(t *testing.T) {
	report := scanCorpus(t)
	sources := scriptsFor(report, "bytecode_test.go", "TestBytecodeHostLinkname", "main")
	if len(sources) == 0 && os.Getenv("IXGO_SUITE") == "local" {
		t.Fatal("missing host link source")
	}
	for _, src := range sources {
		for _, n := range []int{2, 4} {
			ctx := ixgo.NewContext(ixgo.DisableMemo)
			registerLinkedHost(ctx, n*10, n)
			interp, err := ctx.LoadInterp("link.go", src)
			if err != nil {
				t.Fatal(err)
			}
			defer interp.UnsafeRelease()
			if err = interp.RunInit(); err != nil {
				t.Fatal(err)
			}
			ref, err := interp.RunFunc("Run")
			if err != nil {
				t.Fatal(err)
			}
			hosts := ixgo2.Bindings{}
			bindLinkedHost(hosts, n*10, n)
			p, err := compiler.Compile("link.go", src, hosts)
			if err != nil {
				t.Fatal(err)
			}
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			fn, err := i.Bind("Run")
			if err != nil {
				t.Fatal(err)
			}
			got, err := invoke(fn, 1)
			want := []any{n * 10, 10, n}
			if err != nil || !reflect.DeepEqual(ref, ixgo.Tuple(want)) || !reflect.DeepEqual(got.Interface(), want) {
				t.Fatalf("ixgo=%v ixgo2=%v err=%v", ref, got, err)
			}
		}
	}
}

// The fixture asks only about declarations. No package named other is supplied,
// so compiling the exact same AST must still reject the unresolved target.
func TestReplayLinknameWithoutObjectResolution(t *testing.T) {
	src := scriptsFor(scanCorpus(t), "load/linkname_test.go", "TestLinknameWithoutObjectResolution", "p")
	if len(src) == 0 && os.Getenv("IXGO_SUITE") != "local" {
		return
	}
	if len(src) != 1 {
		t.Fatalf("expected one original linkname fixture, got %d", len(src))
	}
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	fs := ctx.FileSet
	file, err := parser.ParseFile(fs, "patch.go", src[0], parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	files := []*ast.File{file}
	want, err := load.ParseLinkname(fs, "p", files)
	if err != nil || len(want) != 2 {
		t.Fatalf("ixgo %v, %v", want, err)
	}
	got, err := compiler.ParseLinkname(fs, "p", files)
	if err != nil || len(got) != 2 || got[0].Name != "f" || got[0].Kind != ast.Fun || got[1].Name != "b" || got[1].Kind != ast.Var {
		t.Fatalf("ixgo2 %+v, %v", got, err)
	}
	for i, ref := range want {
		l := got[i]
		if l.PkgPath != ref.PkgPath || l.Name != ref.Name || l.Kind != ref.Kind || l.Target != ref.Linkname.PkgPath+"."+ref.Linkname.Name {
			t.Fatalf("ixgo %v, ixgo2 %+v", ref, l)
		}
	}
	_, err = compiler.CompileAST(fs, file, nil)
	checkRejection(t, ctx, file, err, "patch.go:4:6: p.f missing function body")
}
