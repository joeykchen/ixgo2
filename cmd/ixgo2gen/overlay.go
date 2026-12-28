package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Select calls before generating their contracts. The overlay contains
// exactly the same contract for every remaining adapter as the full host.
func (g *generator) selectImage(image string) error {
	data, err := os.ReadFile(image)
	if err != nil {
		return err
	}
	names, err := ixgo2.BytecodeImports(data)
	if err != nil {
		return err
	}
	g.keep = make(map[string]bool, len(names))
	for _, name := range names {
		g.keep[name] = true
	}
	return nil
}

// One overlay can collect a host and its extensions, even in separate modules.
// Never modify their normal generated files when specializing for an image.
func (opt outputOptions) writeOverlay(filename string, src []byte, inputs []string) error {
	filename, err := filepath.Abs(filename)
	if err != nil {
		return err
	}
	path, err := filepath.Abs(opt.overlay)
	if err != nil {
		return err
	}
	var overlay struct{ Replace map[string]string }
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &overlay); err != nil {
			return err
		}
		if overlay.Replace == nil {
			return fmt.Errorf("%s: missing overlay Replace map", path)
		}
	} else if os.IsNotExist(err) {
		overlay.Replace = make(map[string]string)
	} else {
		return err
	}
	id := sha256.Sum256([]byte(filename))
	replacement := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.%x.go", filepath.Base(path), id[:8]))
	overlay.Replace[filename] = replacement
	manifest, err := json.MarshalIndent(overlay, "", "  ")
	if err != nil {
		return err
	}
	return opt.publish(inputs, artifact{replacement, src}, artifact{path, append(manifest, '\n')})
}

// Use the same AST for selecting native calls and fingerprinting them.
// A nil selection keeps every adapter. Specializing an image with no
// host calls leaves an empty table but preserves package initialization.
func (g *generator) finishBindings(src *bytes.Buffer) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "bindings_gen.go", src.Bytes(), parser.ParseComments)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]ast.Expr)
	var used map[string]bool
	if g.keep != nil {
		used = make(map[string]bool)
	}
	// Preorder visits the table first. Only selectors in retained entries
	// count toward keeping their import aliases.
	for node := range ast.Preorder(file) {
		if sel, ok := node.(*ast.SelectorExpr); ok && used != nil {
			if pkg := g.imports[selectorPackage(sel)]; pkg != nil {
				used[pkg.Path()] = true
			}
			continue
		}
		table, ok := node.(*ast.CompositeLit)
		if !ok || !ixgo2Selector(table.Type, "Bindings") {
			continue
		}
		table.Elts = slices.DeleteFunc(table.Elts, func(e ast.Expr) bool {
			item, ok := e.(*ast.KeyValueExpr)
			if !ok || !generatedCall(item.Value) {
				return false
			}
			key, ok := item.Key.(*ast.BasicLit)
			if !ok {
				return false
			}
			name, _ := strconv.Unquote(key.Value)
			if g.keep != nil && !g.keep[name] {
				return true
			}
			entries[name] = item.Value
			return false
		})
	}
	if g.keep != nil {
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !used[path] {
				imp.Name = ast.NewIdent("_")
			}
		}
		src.Reset()
		if err := format.Node(src, fset, file); err != nil {
			return nil, err
		}
	}
	if g.contracts != nil {
		if err := g.writeContracts(src, file, entries); err != nil {
			return nil, err
		}
	}
	return format.Source(src.Bytes())
}

// A local variable may shadow an import in a generated adapter.
func selectorPackage(s *ast.SelectorExpr) string {
	if id, ok := s.X.(*ast.Ident); ok && id.Obj == nil {
		return id.Name
	}
	return ""
}

func ixgo2Selector(e ast.Expr, names ...string) bool {
	s, ok := e.(*ast.SelectorExpr)
	return ok && selectorPackage(s) == "ixgo2" && slices.Contains(names, s.Sel.Name)
}

func generatedCall(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident, *ast.SelectorExpr, *ast.FuncLit:
		// Direct functions and inline value method adapters.
		return true
	case *ast.CompositeLit:
		return ixgo2Selector(x.Type, "HostSpec")
	case *ast.CallExpr:
		if fn, ok := x.Fun.(*ast.Ident); ok && strings.HasPrefix(fn.Name, "ixgenBind") {
			return true
		}
		if fn, ok := x.Fun.(*ast.IndexExpr); ok {
			return ixgo2Selector(fn.X, "HostFunc", "HostGetter", "HostHandle", "RecordType", "WrappedType")
		}
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && selectorPackage(sel) == "ixgo2" && strings.HasPrefix(sel.Sel.Name, "BindCommand") {
			return true
		}
		return ixgo2Selector(x.Fun, "ValueQuery", "ValueUpdate", "ValueGetter", "DirectMethod", "HostPredicate", "BindGetter")
	}
	return false
}
