package frontend_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestCompileASTFiles(t *testing.T) {
	fs := token.NewFileSet()
	parse := func(name, src string) *ast.File {
		f, err := parser.ParseFile(fs, name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a := parse("a.go", `package p
 import "lib"
 var n = lib.Seed
 func init(){ n = bump(n) }
//line generated.xgo:42
 func Fail()int{return n / (n-n)}
 `)
	b := parse("b.go", `package p
 func bump(v int)int{return v+1}
 func init(){n*=10}
 func Result()int{return n}`)
	hosts := x.Bindings{"lib": x.SourcePackage{"lib.go": "package lib;var Seed=4"}}
	base := fs.Base()
	for _, tc := range []struct {
		files []*ast.File
		want  int
	}{
		{[]*ast.File{a, b}, 50},
		{[]*ast.File{b, a}, 41},
	} {
		p, err := compiler.CompileASTFiles(fs, tc.files, hosts)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
			i := ixgotest.New(t, q)
			if got := ixgotest.Invoke(t, i, "Result").Int(); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
			if _, err := ixgotest.Bind(t, i, "Fail").Call(); err == nil || !strings.Contains(err.Error(), "generated.xgo:42") {
				t.Fatalf("position: %v", err)
			}
		}
	}
	if _, err := compiler.CompileAST(fs, a, hosts); err == nil {
		t.Fatal("missing declaration accepted")
	}
	if fs.Base() != base {
		t.Fatal("imported sources leaked into the frontend file set")
	}
	for _, files := range [][]*ast.File{nil, {a, nil}, {a, {}}, {a, parse("c.go", "package other")}} {
		if _, err := compiler.CompileASTFiles(fs, files, hosts); err == nil {
			t.Fatal("accepted invalid package")
		}
	}
}
