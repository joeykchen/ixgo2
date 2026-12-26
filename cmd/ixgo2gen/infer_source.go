package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Only packages selected in full can supply native functions automatically.
// A type archive or a single selected file grants no access to its siblings.
type sourceDiscovery struct {
	*manifest
	exports   exportFiles
	automatic map[string]*packageBindings
}

func (d *sourceDiscovery) filename(obj types.Object) string {
	return filepath.Base(d.exports.Positions.Position(obj.Pos()).Filename)
}

func (d *sourceDiscovery) needsSource(fn *types.Func) bool {
	if strings.HasPrefix(fn.Name(), "XGot_") && strings.HasSuffix(fn.Name(), "_Main") {
		return false
	}
	sig := fn.Signature()
	if sig.TypeParams().Len() > 0 {
		return true
	}
	// Select an interface together with its callers. An interface in
	// another file can instead represent a native class or handle.
	for p := range sig.Params().Variables() {
		t := types.Unalias(p.Type())
		if iface, ok := t.Underlying().(*types.Interface); !ok || iface.Empty() {
			continue
		}
		if n, named := t.(*types.Named); !named || n.Obj().Pkg() == fn.Pkg() && d.filename(n.Obj()) == d.filename(fn) {
			return true
		}
	}
	return false
}

// A generic XGo method is a package function whose first argument represents
// the receiver. A named handle interface lets a native class stay opaque.
func (c *classExport) genericMethods(pkg *types.Package, file *ast.File, candidates map[string]*types.Func) []*ast.FuncDecl {
	if c == nil || c.path != pkg.Path() {
		return nil
	}
	var methods []*ast.FuncDecl
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Type.TypeParams == nil || candidates[fn.Name.Name] == nil {
			continue
		}
		recv, ok := genericMethodReceiver(fn.Name.Name)
		if !ok || recv != c.root && recv != c.base {
			continue
		}
		params := candidates[fn.Name.Name].Signature().Params()
		if params.Len() == 0 {
			continue
		}
		_, iface := localHandleInterface(pkg, params.At(0).Type())
		if iface != nil && types.Implements(types.NewPointer(pkg.Scope().Lookup(recv).Type()), iface) {
			methods = append(methods, fn)
		}
	}
	return methods
}

// Prefer whole shared files. For a mixed file only a generic class method
// with a verified native receiver can be selected implicitly.
func (d *sourceDiscovery) inferSources(g *packageBindings, overrides hostSelection) error {
	pkg, err := d.exports.Import(g.Path)
	if err != nil {
		return err
	}
	files := make(map[string]map[string]*types.Func)
	for name, fn := range exportedObjects[*types.Func](pkg) {
		if !slices.Contains(g.Exclude, name) && d.needsSource(fn) {
			file := d.filename(fn)
			if files[file] == nil {
				files[file] = make(map[string]*types.Func)
			}
			files[file][name] = fn
		}
	}
	for _, name := range d.exports.GoFiles[g.Path] {
		if selected := overrides.functions[name]; g.Path == overrides.Path && selected != nil {
			if err := d.projectSource(g, pkg, name, selected); err != nil {
				return fmt.Errorf("%s/%s: %w", g.Path, name, err)
			}
			g.SourceFiles = append(g.SourceFiles, name)
			continue
		}
		if files[name] == nil || slices.Contains(g.SourceFiles, name) {
			continue
		}
		if name == "package.go" {
			fmt.Fprintf(os.Stderr, "skip source %s/%s: reserved filename\n", g.Path, name)
			continue
		}
		src, err := d.exports.Source(g.Path, name, "")
		if err != nil {
			return err
		}
		if err := d.checkSource(g, pkg, src.Tree, files[name], nil); err != nil {
			if methods := d.classes.genericMethods(pkg, src.Tree, files[name]); len(methods) != 0 {
				err = d.projectSource(g, pkg, name, methods)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "skip source %s/%s: %v\n", g.Path, name, err)
				continue
			}
		}
		g.SourceFiles = append(g.SourceFiles, name)
	}
	return nil
}

// Type-check only selected functions, with the file's original import scope.
// Rebuild their imports from resolved uses so native siblings cannot grant APIs.
func (d *sourceDiscovery) projectSource(g *packageBindings, pkg *types.Package, name string, selected []*ast.FuncDecl) error {
	if slices.Contains(g.SourceFiles, name) {
		return fmt.Errorf("cannot select the whole file and individual functions")
	}
	if name == "package.go" {
		return fmt.Errorf("reserved source filename")
	}
	src, err := d.exports.Source(g.Path, name, "")
	if err != nil {
		return err
	}
	file := *src.Tree
	file.Decls = nil
	out := scriptPackage{pkgName: pkg.Name(), imports: make(map[string]string)}
	for _, decl := range src.Tree.Decls {
		switch n := decl.(type) {
		case *ast.GenDecl:
			if n.Tok != token.IMPORT {
				continue
			}
		case *ast.FuncDecl:
			if !slices.Contains(selected, n) {
				continue
			}
			if slices.Contains(g.Exclude, n.Name.Name) {
				return fmt.Errorf("excluded function %s", n.Name)
			}
			if n.Doc != nil && slices.ContainsFunc(n.Doc.List, func(c *ast.Comment) bool {
				return strings.HasPrefix(c.Text, "//go:")
			}) {
				return fmt.Errorf("compiler directive on %s", n.Name)
			}
			out.WriteByte('\n')
			out.Write(src.Data[n.Pos()-file.FileStart : n.End()-file.FileStart])
		}
		file.Decls = append(file.Decls, decl)
	}
	if err := d.checkSource(g, pkg, &file, nil, out.imports); err != nil {
		return err
	}
	return d.exports.Project(g.Path, name, []byte(out.String()))
}

// Automatic discovery validates every export against candidates. A projection
// already contains just the requested functions and collects their used imports.
func (d *sourceDiscovery) checkSource(g *packageBindings, pkg *types.Package, file *ast.File, candidates map[string]*types.Func, imports map[string]string) error {
	local := make(map[string]bool)
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			name := decl.Name.Name
			if decl.Recv != nil || decl.Body == nil || name == "init" || candidates != nil && decl.Name.IsExported() && candidates[name] == nil {
				return fmt.Errorf("native declaration %s", name)
			}
			local[name] = true
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch s := spec.(type) {
				case *ast.ImportSpec:
					if imports != nil && s.Name != nil && s.Name.Name == "." {
						return fmt.Errorf("dot import %s", s.Path.Value)
					}
					if s.Name != nil && s.Name.Name == "_" {
						return fmt.Errorf("side-effect import %s", s.Path.Value)
					}
				case *ast.TypeSpec:
					if d.classes != nil && d.classes.path == g.Path && s.Name.Name == d.classes.work {
						return fmt.Errorf("native work interface %s", s.Name)
					}
					if _, ok := s.Type.(*ast.InterfaceType); !ok {
						return fmt.Errorf("non-interface type %s", s.Name)
					}
					local[s.Name.Name] = true
				case *ast.ValueSpec:
					if decl.Tok == token.VAR {
						return fmt.Errorf("package-level var")
					}
					for _, id := range s.Names {
						local[id.Name] = true
					}
				}
			}
		}
	}

	// Resolve against a fresh scope. File-local helpers are available but
	// private siblings and package variables have no script binding.
	scope := types.NewPackage(g.Path, pkg.Name())
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if _, variable := obj.(*types.Var); !variable && obj.Exported() && !local[name] && !slices.Contains(g.Exclude, name) {
			scope.Scope().Insert(obj)
		}
	}
	cfg := types.Config{Importer: d.exports, Sizes: d.exports.Sizes, DisableUnusedImportCheck: imports != nil}
	info := &types.Info{Uses: make(map[*ast.Ident]types.Object), Selections: make(map[*ast.SelectorExpr]*types.Selection)}
	if err := types.NewChecker(&cfg, d.exports.Positions, scope, info).Files([]*ast.File{file}); err != nil {
		return err
	}

	return d.checkDependencies(pkg, scope, file, info, imports)
}

// Walk in source order so diagnostics are stable. Handle inference in
// inspectSource recognizes direct calls, not references stored in variables.
func (d *sourceDiscovery) checkDependencies(pkg, scope *types.Package, file *ast.File, info *types.Info, imports map[string]string) error {
	builtins := make(builtinIndex)
	var handles, required []string
	direct := make(map[*ast.Ident]bool)
	for node := range ast.Preorder(file) {
		switch n := node.(type) {
		case *ast.CallExpr:
			if id, ok := ast.Unparen(n.Fun).(*ast.Ident); ok {
				direct[id] = true
			}
		case *ast.SelectorExpr:
			if sel := info.Selections[n]; sel != nil {
				if _, ok := sel.Recv().Underlying().(*types.Interface); !ok || !n.Sel.IsExported() {
					return fmt.Errorf("unsupported receiver for %s", n.Sel)
				}
			}
		}
		id, ok := node.(*ast.Ident)
		if !ok {
			continue
		}
		obj := info.Uses[id]
		if p, ok := obj.(*types.PkgName); ok && imports != nil {
			imports[id.Name] = p.Imported().Path()
			continue
		}
		if obj == nil || obj.Pkg() == nil || obj.Pkg() == scope || obj.Parent() != obj.Pkg().Scope() {
			continue
		}
		dep := obj.Pkg()
		if builtins.isBuiltin(dep, obj.Name()) {
			continue
		}
		other := d.automatic[dep.Path()]
		switch o := obj.(type) {
		case *types.Func:
			if other != nil && slices.Contains(other.Exclude, o.Name()) {
				return fmt.Errorf("excluded function %s", o.FullName())
			}
			if other == nil && (d.exports.archives[dep.Path()] != "" || !internalPackage(dep.Path())) {
				return fmt.Errorf("unselected external function %s", o.FullName())
			}
			if _, err := plainSignature(o.Signature(), true); err == nil {
				continue
			}
			// Probe the same conversions used by the native class binder.
			if direct[id] && dep == pkg && d.classes != nil && d.classes.path == pkg.Path() {
				test := packageBindings{Path: pkg.Path(), Exclude: other.Exclude}
				if d.classes.inferHandles(pkg, &test, []string{o.Name()}) == nil && len(test.Handles) != 0 {
					handles = append(handles, test.Handles...)
					continue
				}
			}
			return fmt.Errorf("unsupported function %s", o.FullName())
		case *types.TypeName:
			if dep == pkg {
				if _, ok := o.Type().Underlying().(*types.Interface); ok {
					required = append(required, o.Name())
					continue
				}
			}
			if basic, ok := o.Type().Underlying().(*types.Basic); ok && scalarName(basic) != "" &&
				(other != nil && other.Auto || d.classes != nil && d.classes.path == dep.Path()) {
				continue
			}
			return fmt.Errorf("unsupported type %s.%s", dep.Path(), o.Name())
		default:
			return fmt.Errorf("unsupported dependency %s.%s", dep.Path(), obj.Name())
		}
	}
	for _, name := range required {
		if !slices.Contains(handles, name) {
			return fmt.Errorf("missing interface binding %s", name)
		}
	}
	return nil
}
