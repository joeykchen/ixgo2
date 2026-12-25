package xgofront

import (
	"bytes"
	"errors"
	"go/ast"
	"go/token"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestOperationLocations(t *testing.T) {
	var cache ExportCache
	for _, tc := range []struct {
		want  string
		files map[string][]byte
	}{
		{"helper.xgo:4:1", map[string][]byte{
			"main.xgo":   []byte("boom(1)\n"),
			"helper.xgo": []byte("func boom(n int) {\n  cb := func() {\n    if n > 0 {\n      panic(\"nested\")\n    }\n  }\n  cb()\n}\n"),
		}},
		{"Task.gox:2:1", map[string][]byte{"Task.gox": []byte("n := 2\npanic(n)\n")}},
		{"divide.xgo:2:1", map[string][]byte{"divide.xgo": []byte("n := 0\n_ = 1/n\n")}},
		{"index.xgo:3:1", map[string][]byte{"index.xgo": []byte("v := []int{1}\ni := 5\n_ = v[i]\n")}},
		{"make.xgo:2:1", map[string][]byte{"make.xgo": []byte("n := -1\n_ = make([]int,n)\n")}},
		{"array.xgo:2:1", map[string][]byte{"array.xgo": []byte("v := []int{1}\n_ = [2]int(v)\n")}},
		{"call.xgo:2:1", map[string][]byte{"call.xgo": []byte("var f func()\nf()\n")}},
	} {
		t.Run(tc.want, func(t *testing.T) {
			cfg := Config{}
			pkg, err := cfg.Parse(tc.files)
			if err != nil {
				t.Fatal(err)
			}
			before, err := pkg.ToSource()
			if err != nil {
				t.Fatal(err)
			}
			tree, err := pkg.AST()
			if err != nil {
				t.Fatal(err)
			}
			after, err := pkg.ToSource()
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("AST changed generated source: %v\n%s\n%s", err, before, after)
			}
			check := func(src *Source) error {
				return checkFaultPosition(t, src, tc.want)
			}
			if err := check(tree); err != nil {
				t.Fatal(err)
			}
			if err := cache.WithAST(cfg, tc.files, check); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func checkFaultPosition(t *testing.T, src *Source, want string) error {
	t.Helper()
	p, err := compiler.CompileAST(src.Fset, src.File, nil)
	if err != nil {
		return err
	}
	img, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		return err
	}
	q, err := ixgo2.LoadBytecode(img)
	if err != nil {
		return err
	}
	for _, prog := range []*ixgo2.Program{p, q} {
		inst, err := prog.New()
		if err != nil {
			return err
		}
		main, err := inst.Bind("main")
		if err != nil {
			return err
		}
		_, err = main.Call()
		var fault *ixgo2.PanicError
		if !errors.As(err, &fault) || fault.Position.String() != want {
			t.Fatalf("wanted fault at %s, got %v", want, err)
		}
	}
	return nil
}

func TestGeneratedPositionFallback(t *testing.T) {
	set := token.NewFileSet()
	actual := set.AddFile("real.go", -1, 10).Pos(5)
	arg := &ast.BinaryExpr{X: ast.NewIdent("a"), Y: ast.NewIdent("b"), OpPos: actual}
	call := &ast.CallExpr{Fun: ast.NewIdent("f"), Args: []ast.Expr{arg}}
	stmt := &ast.ExprStmt{X: call}
	fn := &ast.FuncDecl{
		Name: ast.NewIdent("main"),
		Type: &ast.FuncType{Params: &ast.FieldList{}},
		Body: &ast.BlockStmt{List: []ast.Stmt{stmt}},
	}
	src := Source{
		Fset: set,
		File: &ast.File{Name: ast.NewIdent("main"), Decls: []ast.Decl{fn}},
		comments: map[ast.Stmt]*ast.CommentGroup{
			stmt: {List: []*ast.Comment{{Text: "//line C:/app/file.xgo:42"}}},
		},
	}
	src.prepareGoFile()
	if pos := set.Position(call.Lparen); pos.String() != "C:/app/file.xgo:42" || pos.Column != 0 {
		t.Fatalf("position %#v", pos)
	}
	if arg.OpPos != actual || call.Ellipsis.IsValid() {
		t.Fatal("overwrote real or optional tokens")
	}
}

func TestExportCacheImagePositions(t *testing.T) {
	cfg := Config{Declarations: map[string]string{"example.org/lib": "package lib; func Double(n int) int"}}
	bindings := ixgo2.Bindings{"example.org/lib.Double": func(n int) int { return n * 2 }}
	build := func(cache *ExportCache, source string) [2][]byte {
		t.Helper()
		var data [2][]byte
		files := map[string][]byte{"main.xgo": []byte(source)}
		err := cache.WithAST(cfg, files, func(src *Source) error {
			p, err := compiler.CompileAST(src.Fset, src.File, bindings)
			if err != nil {
				return err
			}
			if data[0], err = ixgo2.MarshalBytecode(p); err != nil {
				return err
			}
			data[1], err = ixgo2.MarshalEntryPoints(p, "Run")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range data {
			p, err := (ixgo2.LoadOptions{}).LoadBytecode(raw, bindings)
			if err != nil {
				t.Fatal(err)
			}
			if got := ixgotest.Run(t, p, "Run").Int(); got != 42 {
				t.Fatal(got)
			}
		}
		return data
	}
	const a = "func Run() int { return 42 }"
	const b = "import \"example.org/lib\"\nfunc Run() int {return lib.Double(21)}"
	var cache ExportCache
	first := build(&cache, a)
	build(&cache, b)
	warm, cold := build(&cache, a), build(new(ExportCache), a)
	for j := range first {
		if !bytes.Equal(first[j], warm[j]) || !bytes.Equal(first[j], cold[j]) || bytes.Contains(warm[j], []byte("example.org/lib/package.go")) {
			t.Errorf("image %d depends on import history: first %d, warm %d, cold %d", j, len(first[j]), len(warm[j]), len(cold[j]))
		}
	}
}

func TestStatementAnchors(t *testing.T) {
	rangeStmt := &ast.RangeStmt{}
	for _, node := range []ast.Node{&ast.ForStmt{}, rangeStmt, &ast.IfStmt{}, &ast.SwitchStmt{},
		&ast.TypeSwitchStmt{}, &ast.SelectStmt{}, &ast.CommClause{}, &ast.CaseClause{},
		&ast.BranchStmt{}, &ast.ReturnStmt{}, &ast.GoStmt{}, &ast.DeferStmt{}, &ast.CompositeLit{}} {
		anchorOperation(node, 42)
		anchorOperation(node, 43)
		if node.Pos() != 42 {
			t.Errorf("%T anchored at %v", node, node.Pos())
		}
	}
	if rangeStmt.Range != 42 || rangeStmt.TokPos.IsValid() {
		t.Fatalf("range statement: %#v", rangeStmt)
	}
}

func TestLinknameDirective(t *testing.T) {
	const script = "import _ \"unsafe\"\n//go:linkname alias example.org/lib.F\nfunc alias() int\necho alias()"
	src, err := (Config{}).AST(map[string][]byte{"main.xgo": []byte(script)})
	if err != nil {
		t.Fatal(err)
	}
	links, err := compiler.ParseLinkname(src.Fset, "main", src.Files())
	if err != nil || len(links) != 1 || links[0].Name != "alias" || links[0].Target != "example.org/lib.F" {
		t.Fatalf("missing linkname: %+v %v", links, err)
	}
}
