package upstream

import (
	"bytes"
	"go/ast"
	"testing"

	"github.com/goplus/gogen"
	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

func directoryScript(t *testing.T) (string, []byte) {
	t.Helper()
	body := fixtureBlock(t, gshTests, "TestBuildDirAndParseAPIs").List
	src := body[1].(*ast.AssignStmt).Rhs[0].(*ast.CallExpr)
	write := body[2].(*ast.IfStmt).Init.(*ast.AssignStmt).Rhs[0].(*ast.CallExpr)
	name := write.Args[0].(*ast.CallExpr).Args[1]
	return fixtureString(t, name), []byte(fixtureString(t, src.Args[0]))
}

func compareXGoSource(t *testing.T, ref *xgobuild.Package, p *xgofront.Package) []byte {
	t.Helper()
	before, err := p.ToSource()
	if err != nil || len(before) == 0 {
		t.Fatal(err)
	}
	refSrc, err := ref.ToSource()
	if err != nil || !bytes.Equal(before, refSrc) {
		t.Fatalf("ref (%v) %q / %q", err, refSrc, before)
	}

	return before
}

func TestReplayXGoPackage(t *testing.T) {
	name, data := directoryScript(t)
	c := xgobuild.NewContext(ixgo.NewContext(0))
	ref, err := c.ParseFile(name, string(data))
	if err != nil {
		t.Fatal(err)
	}
	p, err := (xgofront.Config{}).Parse(map[string][]byte{name: data})
	if err != nil {
		t.Fatal(err)
	}
	if p.MainPkg() == nil || ref.MainPkg() == nil {
		t.Fatal("no main package")
	}
	// The reference can enumerate an additional empty compiler file.
	count := func(main *gogen.Package, visit func(func(*gogen.Package, string))) int {
		n := 0
		visit(func(pkg *gogen.Package, name string) {
			if pkg != main {
				t.Fatal("wrong file owner")
			}
			if len(pkg.ASTFile(name).Decls) > 0 {
				n++
			}
		})
		return n
	}
	a, b := count(ref.MainPkg(), ref.ForEachFile), count(p.MainPkg(), p.ForEachFile)
	if a == 0 || a != b {
		t.Fatal(a, b)
	}
	if v, e := ref.ToAst(); e != nil || v == nil {
		t.Fatal(v, e)
	}
	before := compareXGoSource(t, ref, p)
	tree, err := p.AST()
	if err != nil {
		t.Fatal(err)
	}
	again, err := p.AST()
	if err != nil || again != tree {
		t.Fatal("rebuilt syntax tree")
	}
	after, err := p.ToSource()
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal(err, "unstable source")
	}
	var out bytes.Buffer
	prog, err := compiler.CompileAST(tree.Fset, tree.File, ixgo2.PrintBindings(&out))
	if err != nil {
		t.Fatal(err)
	}
	i, err := prog.New()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = instructionCall(t, i, 1, "main"); err != nil || out.String() != "hi\n" {
		t.Fatal(err, out.String())
	}
}

func TestReplayXGoEmptyPackage(t *testing.T) {
	ref := new(xgobuild.Package)
	p := new(xgofront.Package)
	if ref.MainPkg() != nil || p.MainPkg() != nil {
		t.Fatal("nonempty package")
	}
	fail := func(*gogen.Package, string) { t.Fatal("visited empty package") }
	ref.ForEachFile(fail)
	p.ForEachFile(fail)
	if _, e := ref.ToAst(); e == nil {
		t.Fatal("reference AST")
	}
	if _, e := ref.ToSource(); e == nil {
		t.Fatal("reference source")
	}
	if tree, e := p.AST(); tree != nil || e == nil {
		t.Fatal(tree, e)
	}
	if src, e := p.ToSource(); src != nil || e == nil {
		t.Fatal(src, e)
	}
}
