package upstream

import (
	"bytes"
	"go/ast"
	"testing"

	"github.com/goplus/ixgo"
	refsys "github.com/goplus/ixgo/fsys"
	refar "github.com/goplus/ixgo/fsys/txtar"
	"github.com/goplus/ixgo/fsys/xgofsys"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/fsys"
	"github.com/joeykchen/ixgo2/fsys/txtar"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
	"golang.org/x/tools/go/ssa"
)

// Recover the exact data variable and implicit program name passed to
// SplitFiles by the original test. The two loaders parse separate copies.
func moduleArchive(t *testing.T, test string) (string, string) {
	t.Helper()
	const file = "fsys/fsys_test.go"
	call := fixtureBlock(t, file, test).List[0].(*ast.AssignStmt).Rhs[0].(*ast.CallExpr)
	name := call.Args[0].(*ast.CallExpr).Args[0].(*ast.Ident).Name
	for n := range ast.Preorder(fixtureFile(t, file)) {
		if v, ok := n.(*ast.ValueSpec); ok && v.Names[0].Name == name {
			return fixtureString(t, v.Values[0]), fixtureString(t, call.Args[1])
		}
	}
	t.Fatalf("missing module archive %q in %s", name, file)
	return "", ""
}

func TestReplayGoModule(t *testing.T) {
	for _, test := range []string{"TestFS", "TestFileSystem"} {
		t.Run(test, func(t *testing.T) { checkSourceModule(t, test) })
	}
}

func TestReplayXGoModule(t *testing.T) { checkSourceModule(t, "TestXGoFileSystem") }

func checkSourceModule(t *testing.T, test string) {
	t.Helper()
	raw, prog := moduleArchive(t, test)
	files, err := txtar.SplitFiles([]byte(raw), prog)
	if err != nil {
		t.Fatal(err)
	}
	root, err := files.FS()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	hosts := ixgo2.PrintBindings(&out)
	var p *ixgo2.Program
	var front *xgofront.Package
	if test == "TestXGoFileSystem" {
		module, e := (xgofront.Config{UseModuleVersion: true}).ParseModule(root)
		if e != nil {
			t.Fatal(e)
		}
		tree, e := module.AST()
		if e != nil {
			t.Fatal(e)
		}
		front = module.Package
		p, err = (xgo.Host{Bindings: hosts}).CompileAST(tree)
	} else {
		p, err = fsys.CompileWithOptions(root, hosts, compiler.Options{UseModuleVersion: true})
	}
	if err != nil {
		t.Fatal(err)
	}

	ctx := ixgo.NewContext(0)
	ref, err := referenceModule(t, ctx, raw, prog, test, front)
	if err != nil {
		t.Fatal(err)
	}
	referenceOutput.Reset()
	code, err := ctx.RunPkg(ref, "", nil)
	want := referenceOutput.String()
	if code != 0 || err != nil || want == "" {
		t.Fatal(code, err, want)
	}

	checkSourceEntry(t, p, &out, "main", want)
}

func checkSourceEntry(t *testing.T, p *ixgo2.Program, out *bytes.Buffer, entry, want string) {
	t.Helper()
	wire, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	// Imported source packages are already in the image.
	loaded, err := (ixgo2.LoadOptions{}).LoadBytecode(wire, ixgo2.PrintBindings(out))
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*ixgo2.Program{p, loaded} {
		for _, budget := range []int{1, limit} {
			out.Reset()
			i, err := program.NewWithConfig(ixgo2.InstanceConfig{InitBudget: limit})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := instructionCall(t, i, budget, entry); err != nil || out.String() != want {
				t.Fatalf("loaded=%t budget=%d: %q want %q, %v", program == loaded, budget, out.String(), want, err)
			}
		}
	}
}

func referenceModule(t *testing.T, ctx *ixgo.Context, raw, prog, test string, front *xgofront.Package) (*ssa.Package, error) {
	t.Helper()
	files, err := refar.SplitFiles([]byte(raw), prog)
	if err != nil {
		return nil, err
	}
	if test == "TestFS" {
		root, e := refar.FS(files, nil)
		if e != nil {
			return nil, e
		}
		err = refsys.SetBuildFS(ctx, root, true)
	} else {
		root, e := refar.FileSystem(files, nil)
		if e != nil {
			return nil, e
		}
		if test == "TestXGoFileSystem" {
			frontend := xgobuild.NewContext(ctx)
			if err := xgofsys.SetBuildFileSystem(ctx, frontend, root, true); err != nil {
				return nil, err
			}
			ref, err := frontend.ParseFSDir(root, ".")
			if err != nil {
				return nil, err
			}
			return ctx.LoadFile("main.go", compareXGoSource(t, ref, front))
		}
		err = refsys.SetBuildFileSystem(ctx, root, true)
	}
	if err != nil {
		return nil, err
	}
	return ctx.LoadDirEx(".", false, func(name, _ string) (string, bool) { return name, true })
}
