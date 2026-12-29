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

	"github.com/joeykchen/ixgo2/internal/engine/image"
)

// Select calls before generating their contracts. The overlay contains
// exactly the same contract for every remaining adapter as the full host.
func (g *generator) selectImage(filename string) error {
	data, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	g.image, err = image.Inspect(data)
	return err
}

// Only -xgolib has a known set of packages and no initialization hooks.
// A custom base may supply arbitrary names or perform registration.
func (m manifest) needsBase(keep map[string]bool) bool {
	if keep == nil || m.preset == nil {
		return m.Base != ""
	}
	for key := range keep {
		i := strings.LastIndexByte(key, '.')
		if i > 0 && slices.Contains(m.preset, key[:i]) && !slices.Contains(m.omit, key[:i]) {
			return true
		}
	}
	return false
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
	keep := g.image.Hosts
	unused := make(map[*ast.Object]bool)
	if g.classResolvers {
		for _, name := range []string{"resolveProject", "resolveWork", "resolvePeer"} {
			if obj := file.Scope.Lookup(name); obj != nil {
				unused[obj] = true
			}
		}
	}
	// Preorder selects the table before visiting its retained calls. A
	// resolver can also be passed by value. Only count actual references.
	for node := range ast.Preorder(file) {
		if id, ok := node.(*ast.Ident); ok && unused[id.Obj] && id.Pos() != id.Obj.Pos() {
			delete(unused, id.Obj)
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
			if keep != nil && !keep[name] {
				return true
			}
			entries[name] = item.Value
			return false
		})
	}
	if len(unused) != 0 {
		file.Decls = slices.DeleteFunc(file.Decls, func(d ast.Decl) bool {
			fn, ok := d.(*ast.FuncDecl)
			return ok && unused[fn.Name.Obj]
		})
	}
	trimmed := keep != nil || len(unused) != 0
	if trimmed {
		// Only retained bindings and helpers keep their import aliases.
		used := make(map[string]bool)
		for node := range ast.Preorder(file) {
			if sel, ok := node.(*ast.SelectorExpr); ok {
				if pkg := g.imports[selectorPackage(sel)]; pkg != nil {
					used[pkg.Path()] = true
				}
			}
		}
		for _, imp := range file.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !used[path] {
				imp.Name = ast.NewIdent("_")
			}
		}
	}
	compact := g.cacheBindings && compactBindingTable(file)
	if trimmed || compact {
		src.Reset()
		if err := format.Node(src, fset, file); err != nil {
			return nil, err
		}
	}
	if compact {
		src.WriteString(bindingStore)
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
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && selectorPackage(sel) == "ixgo2" && strings.HasPrefix(sel.Sel.Name, "Bind") {
			return true
		}
		return ixgo2Selector(x.Fun, "ValueQuery", "ValueUpdate", "ValueGetter", "DirectMethod", "HostPredicate")
	}
	return false
}

// Reuse the map write barrier across a large, once-built player table.
// This is the generator's own first statement, after overlay selection.
// The same expressions remain available for hashing with their helper
// and import references intact.
func compactBindingTable(file *ast.File) bool {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "ixgenBuildBindings" || fn.Body == nil || len(fn.Body.List) == 0 {
			continue
		}
		body := fn.Body.List
		init, ok := body[0].(*ast.AssignStmt)
		if !ok || len(init.Rhs) != 1 {
			return false
		}
		table, ok := init.Rhs[0].(*ast.CompositeLit)
		if !ok || !ixgo2Selector(table.Type, "Bindings") || len(table.Elts) < 16 {
			return false
		}
		size := &ast.BasicLit{Kind: token.INT, Value: strconv.Itoa(len(table.Elts))}
		stmts := make([]ast.Stmt, 1, len(body)+len(table.Elts))
		stmts[0] = init
		for _, entry := range table.Elts {
			item, ok := entry.(*ast.KeyValueExpr)
			if !ok {
				return false
			}
			target := &ast.Ident{NamePos: item.Pos(), Name: "ixgenTable"}
			store := &ast.Ident{NamePos: item.Pos(), Name: "ixgenStore"}
			stmts = append(stmts, &ast.ExprStmt{X: &ast.CallExpr{Fun: store, Args: []ast.Expr{target, item.Key, item.Value}}})
		}
		init.Rhs[0] = &ast.CallExpr{Fun: ast.NewIdent("make"), Args: []ast.Expr{table.Type, size}}
		fn.Body.List = append(stmts, body[1:]...)
		return true
	}
	return false
}

const bindingStore = `
// Share one map assignment across the cold initialization of all adapters.
//
//go:noinline
func ixgenStore(dst ixgo2.Bindings, name string, value any) { dst[name] = value }
`
