package upstream

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	// Use the exact packages registered by the upstream TestPatch programs.
	_ "github.com/goplus/ixgo/pkg/github.com/goplus/xgo/tpl"
	_ "github.com/goplus/ixgo/pkg/github.com/goplus/xgo/tpl/variant"
	_ "github.com/goplus/ixgo/pkg/github.com/goplus/xgo/tpl/variant/delay"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

const variantPkg = tplPkg + "/variant"
const delayPkg = variantPkg + "/delay"

// Select whole declarations from a dependency in the active module graph.
// Keep generic functions and callbacks in the VM, including calls made by
// closures after the original entry has returned.
func sourceAPI(file string, names ...string) (x.SourcePackage, error) {
	fs := token.NewFileSet()
	tree, err := parser.ParseFile(fs, file, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	api := make(map[string]ast.Decl)
	for _, d := range tree.Decls {
		switch q := d.(type) {
		case *ast.FuncDecl:
			if q.Recv == nil {
				api[q.Name.Name] = q
			}
		case *ast.GenDecl:
			for _, spec := range q.Specs {
				var name string
				switch s := spec.(type) {
				case *ast.ImportSpec:
					name, _ = strconv.Unquote(s.Path.Value)
				case *ast.TypeSpec:
					name = s.Name.Name
				default:
					continue
				}
				api[name] = &ast.GenDecl{Tok: q.Tok, Specs: []ast.Spec{spec}}
			}
		}
	}
	var code strings.Builder
	fmt.Fprintln(&code, "package", tree.Name)
	for _, name := range names {
		decl := api[name]
		if decl == nil {
			return nil, fmt.Errorf("%s: missing declaration %q", file, name)
		}
		if err := format.Node(&code, fs, decl); err != nil {
			return nil, err
		}
		code.WriteByte('\n')
	}
	return x.SourcePackage{filepath.Base(file): code.String()}, nil
}

func bindTPLPatch(pkg string, hosts x.Bindings) error {
	add := func(name string, api ...string) error {
		root := os.Getenv("IXGO_XGO_ROOT")
		if root == "" {
			return fmt.Errorf("set IXGO_XGO_ROOT to the XGo module directory or use bench/align.sh")
		}
		file := filepath.Join(root, strings.TrimPrefix(name, "github.com/goplus/xgo/"), path.Base(name)+".go")
		files, err := sourceAPI(file, api...)
		if err != nil {
			return err
		}
		hosts[name] = files
		return nil
	}
	switch pkg {
	case tplPkg:
		return add(tplPkg, "ListOp")
	case delayPkg:
		if err := add(delayPkg, variantPkg, "ListOp"); err != nil {
			return err
		}
		fallthrough
	case variantPkg:
		return add(variantPkg, "DelayValue", "Eval", "ListOp")
	}
	return nil
}

func TestReplayTPLEvaluation(t *testing.T) {
	if os.Getenv("IXGO_XGO_ROOT") == "" {
		t.Skip("use bench/align.sh to supply XGo sources")
	}
	const src = `package main
import (
	"github.com/goplus/xgo/tpl"
	"github.com/goplus/xgo/tpl/variant"
	"github.com/goplus/xgo/tpl/variant/delay"
)
func Run() int {
 n := 0
 value := func() any { n++; return n }
 in := []any{value, []any{[]any{",", value}}}
 raw := tpl.ListOp(in, func(v any) bool { _, ok := v.(func() any); return ok })
 if !raw[0] || !raw[1] || n != 0 { panic("eager list") }
 op := func(v any) int { return v.(int) }
 first := variant.ListOp(in, op)
 out := first[0]*10 + first[1]
 next := delay.ListOp(in, op, func(v []int){out = out*100 + v[0]*10 + v[1]}).(func() any)
 if n != 2 || out != 12 { panic("early evaluation") }
 next()
 next()
 return out
}`
	h := x.Bindings{}
	for _, pkg := range []string{tplPkg, delayPkg} {
		if err := bindTPLPatch(pkg, h); err != nil {
			t.Fatal(err)
		}
	}
	ref := loadReference(t, src)
	want, err := ref.RunFunc("Run")
	if err != nil || want != 123456 {
		t.Fatal(want, err)
	}
	p, err := compiler.Compile("main.go", src, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, cachedProgram(t, p)} {
		for _, budget := range []int{limit, 1} {
			got, e := instructionCall(t, matrixInstance(t, prog), budget, "Run")
			if e != nil || got.Interface() != want {
				t.Fatal(got, e)
			}
		}
	}
}
