package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"golang.org/x/mod/module"
)

// Adapters live beside their generated callers. A split runtime cannot
// import the compiler package that depends on it.
func adapterPath(pkg, file string, split bool) (string, error) {
	prefix := ""
	if split {
		prefix = "runtime/"
	}
	file = strings.TrimPrefix(file, prefix)
	if module.CheckFilePath(file) != nil || path.Base(file) != file || path.Ext(file) != ".go" || sourcefs.IgnoreGo(file, false) {
		return "", fmt.Errorf("%s: expected a host Go filename, got %q", pkg, file)
	}
	return prefix + file, nil
}

// Explicitly listed host files grant exported functions and static call-frame
// adapters to one script package. Check only their signatures, so the host
// can import its own dependencies before its first successful build.
func (g *generator) emitAdapters(group packageBindings, root fs.FS, m *manifest) error {
	host := m.Package
	factoryNames := m.classes.factoryNames()
	if g.split() {
		host = "runtime"
	}
	for _, file := range group.Adapters {
		var err error
		if g.extension == nil {
			file, err = adapterPath(group.Path, file, g.split())
			if err != nil {
				return err
			}
		}
		src, fset, err := g.hostFile(root, file)
		if err != nil {
			return err
		}
		if name := src.Tree.Name.Name; name != host {
			return fmt.Errorf("%s: expected host package %s, found %s", file, host, name)
		}
		imports := sourceImports(src, nil)
		// The shared tree has no object resolution. Parse a private copy
		// for contracts so a local can safely shadow an import alias.
		if g.contracts != nil && len(imports) != 0 {
			fset = token.NewFileSet()
			src.Tree, err = parser.ParseFile(fset, file, src.Data, 0)
			if err != nil {
				return err
			}
		}
		unit, direct := adapterSignatures(src.Tree, imports)
		if len(unit.Decls) == 0 {
			return fmt.Errorf("%s: no exported host functions", file)
		}
		cfg := types.Config{IgnoreFuncBodies: true}
		pkg, err := cfg.Check(group.Path, fset, []*ast.File{unit}, nil)
		if err != nil {
			return fmt.Errorf("adapter signatures must use builtin types: %w", err)
		}
		for _, name := range pkg.Scope().Names() {
			key := group.Path + "." + name
			if err := g.claim(key); err != nil {
				return err
			}
			sig := pkg.Scope().Lookup(name).(*types.Func).Signature()
			if slices.Contains(factoryNames, name) || reservedName(name) || g.isBuiltin(pkg, name) || sig.TypeParams().Len() != 0 {
				return fmt.Errorf("%s: invalid host adapter %s", file, name)
			}
			g.reserved[name] = true
			if init := direct[name]; init != nil {
				if g.contracts != nil {
					normalizeImports(init, imports)
					g.contracts[key] = bindingContract{native: init}
				}
				fmt.Fprintf(&g.calls, "%q: %s,\n", key, name)
			} else if err := g.emitFunction(sig, key, name, functionOptions{}); err != nil {
				return fmt.Errorf("%s: %s: %w", file, name, err)
			}
		}
	}
	return nil
}

// Represent var F = ixgo2.HostFunc[func(...)](invoke) by its script
// signature for the same type and duplicate checks as ordinary functions.
// Never infer a grant from a variable's name or its declared type.
func adapterSignatures(src *ast.File, imports map[string]string) (*ast.File, map[string]ast.Expr) {
	direct := make(map[string]ast.Expr)
	var decls []ast.Decl
	for _, decl := range src.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.IsExported() {
				decls = append(decls, d)
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR || len(imports) == 0 {
				continue
			}
			for _, spec := range d.Specs {
				v := spec.(*ast.ValueSpec)
				if v.Type != nil || len(v.Names) != len(v.Values) {
					continue
				}
				for i, name := range v.Names {
					if sig := hostFuncSignature(v.Values[i], imports); sig != nil && name.IsExported() {
						direct[name.Name] = v.Values[i]
						decls = append(decls, &ast.FuncDecl{Name: name, Type: sig})
					}
				}
			}
		}
	}
	unit := *src
	unit.Imports, unit.Decls = nil, decls
	return &unit, direct
}

func hostFuncSignature(expr ast.Expr, imports map[string]string) *ast.FuncType {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || call.Ellipsis.IsValid() {
		return nil
	}
	inst, ok := call.Fun.(*ast.IndexExpr)
	if !ok {
		return nil
	}
	fn, ok := inst.X.(*ast.SelectorExpr)
	if !ok || fn.Sel.Name != "HostFunc" && fn.Sel.Name != "HostAsync" {
		return nil
	}
	if imports[selectorPackage(fn)] != runtimePath {
		return nil
	}
	sig, _ := inst.Index.(*ast.FuncType)
	return sig
}
