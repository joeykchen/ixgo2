package upstream

import (
	"go/ast"
	"testing"
	"testing/fstest"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/goplus/xgo/parser/fsx"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestReplayXGoRecovery(t *testing.T) {
	body := fixtureBlock(t, gshTests, "TestBuildFileRecover").List
	call := func(i int) []ast.Expr {
		return body[i+1].(*ast.IfStmt).Init.(*ast.AssignStmt).Rhs[0].(*ast.CallExpr).Args
	}
	name := fixtureString(t, call(0)[1])
	bad := fixtureString(t, call(0)[2])
	good := fixtureString(t, call(1)[2])
	ctx := ixgo.NewContext(0)
	badBuild := func(_ []byte, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected a build error")
		}
	}
	badBuild(xgobuild.BuildFile(ctx, name, bad))
	badBuild(xgobuild.BuildFile(nil, name, good))
	badBuild(xgobuild.BuildDir(nil, "."))
	badBuild(xgobuild.BuildFSDir(nil, fsx.Local, "."))
	cfg := xgofront.Config{}
	files := map[string][]byte{name: []byte(bad)}
	if p, err := cfg.Parse(files); err == nil || p != nil {
		t.Fatal(p, err)
	}
	if p, err := cfg.ParseFS(fstest.MapFS{name: {Data: []byte(bad)}}); err == nil || p != nil {
		t.Fatal(p, err)
	}
	if p, err := cfg.Generate(files); err == nil || p != nil {
		t.Fatal(p, err)
	}
	if p, err := cfg.AST(files); err == nil || p != nil {
		t.Fatal(p, err)
	}
	if p, err := cfg.ParseFS(nil); err == nil || p != nil {
		t.Fatal(p, err)
	}
	ref, err := xgobuild.NewContext(ctx).ParseFile(name, good)
	if err != nil {
		t.Fatal(err)
	}
	files[name] = []byte(good)
	p, err := cfg.Parse(files)
	if err != nil {
		t.Fatal(err)
	}
	compareXGoSource(t, ref, p)
}
