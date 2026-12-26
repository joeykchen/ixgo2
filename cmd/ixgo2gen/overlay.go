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
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// One overlay can collect a host and its extensions, even in separate modules.
// Never modify their normal generated files when specializing for an image.
func (opt outputOptions) writeOverlay(filename string, src []byte, imports map[string]*types.Package) error {
	data, err := os.ReadFile(opt.image)
	if err != nil {
		return err
	}
	names, err := ixgo2.BytecodeImports(data)
	if err != nil {
		return err
	}
	src, err = trimBindings(src, imports, names)
	if err != nil {
		return err
	}
	filename, err = filepath.Abs(filename)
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
	if err := opt.writeFile(replacement, src); err != nil {
		return err
	}
	return opt.writeFile(path, append(manifest, '\n'))
}

// Only trim callable entries in the generated table. Type registrations,
// initialization, per-package fingerprints and the base library stay intact.
// Let the Go linker discard helpers unreachable from the remaining adapters.
func trimBindings(src []byte, imports map[string]*types.Package, names []string) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "bindings_gen.go", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	// Preorder visits the table before its entries. Only the retained
	// selectors contribute package references, regardless of import count.
	used := make(map[string]bool)
	for node := range ast.Preorder(file) {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if pkg := imports[selectorPackage(sel)]; pkg != nil {
				used[pkg.Path()] = true
			}
			continue
		}
		table, ok := node.(*ast.CompositeLit)
		if !ok {
			continue
		}
		_, contracts := table.Type.(*ast.MapType)
		if !contracts && !ixgo2Selector(table.Type, "Bindings") {
			continue
		}
		table.Elts = slices.DeleteFunc(table.Elts, func(e ast.Expr) bool {
			item, ok := e.(*ast.KeyValueExpr)
			if !ok || !contracts && !generatedCall(item.Value) {
				return false
			}
			key, ok := item.Key.(*ast.BasicLit)
			if !ok {
				return false
			}
			if contracts {
				value, ok := item.Value.(*ast.BasicLit)
				if !ok || !strings.HasPrefix(value.Value, `"v1:adapter:`) {
					return false
				}
			}
			name, err := strconv.Unquote(key.Value)
			_, keep := slices.BinarySearch(names, name)
			return err == nil && !keep
		})
	}
	// Retain package initialization even when its last binding is gone.
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		if !used[path] {
			imp.Name = ast.NewIdent("_")
		}
	}
	var out bytes.Buffer
	err = format.Node(&out, fset, file)
	return out.Bytes(), err
}

// A local variable may shadow an import in a generated adapter.
func selectorPackage(s *ast.SelectorExpr) string {
	if id, ok := s.X.(*ast.Ident); ok && id.Obj == nil {
		return id.Name
	}
	return ""
}

func ixgo2Selector(e ast.Expr, name string) bool {
	s, ok := e.(*ast.SelectorExpr)
	return ok && s.Sel.Name == name && selectorPackage(s) == "ixgo2"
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
			return ixgo2Selector(fn.X, "HostFunc") || ixgo2Selector(fn.X, "HostHandle")
		}
		return ixgo2Selector(x.Fun, "DirectMethod")
	}
	return false
}
