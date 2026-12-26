package main

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"golang.org/x/mod/module"
)

// Adapters live beside their generated callers. A split runtime cannot
// import the compiler package that depends on it.
func (group *packageBindings) adapterPath(file string, split bool) (string, error) {
	prefix := ""
	if split {
		prefix = "runtime/"
	}
	file = strings.TrimPrefix(file, prefix)
	if module.CheckFilePath(file) != nil || path.Base(file) != file || path.Ext(file) != ".go" || sourcefs.IgnoreGo(file, false) {
		return "", fmt.Errorf("%s: expected a host Go filename, got %q", group.Path, file)
	}
	return prefix + file, nil
}

// Explicitly listed host files grant exported functions and static call-frame
// adapters to one script package. Check only their signatures, so the host
// can import its own dependencies before its first successful build.
func (g *generator) emitAdapters(group packageBindings, root fs.FS, host string) error {
	if g.split() {
		host = "runtime"
	}
	for _, file := range group.Adapters {
		var err error
		if group.extension == nil {
			file, err = group.adapterPath(file, g.split())
			if err != nil {
				return err
			}
		}
		src, fset, err := group.hostFile(root, file)
		if err != nil {
			return err
		}
		if name := src.Tree.Name.Name; name != host {
			return fmt.Errorf("%s: expected host package %s, found %s", file, host, name)
		}
		unit, direct := adapterSignatures(src.Tree)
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
			if name == g.factory || reservedName(name) || g.isBuiltin(pkg, name) || sig.TypeParams().Len() != 0 {
				return fmt.Errorf("%s: invalid host adapter %s", file, name)
			}
			g.reserved[name] = true
			if init := direct[name]; init != nil {
				if g.contracts != nil {
					var text strings.Builder
					if err := format.Node(&text, token.NewFileSet(), init); err != nil {
						return err
					}
					g.contracts[key] = bindingContract{script: text.String()}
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
func adapterSignatures(src *ast.File) (*ast.File, map[string]ast.Expr) {
	aliases := make(map[string]bool)
	for _, spec := range src.Imports {
		if pkg, _ := strconv.Unquote(spec.Path.Value); pkg == runtimePath {
			name := "runtime"
			if spec.Name != nil {
				name = spec.Name.Name
			}
			if validPackageName(name) {
				aliases[name] = true
			}
		}
	}
	direct := make(map[string]ast.Expr)
	var decls []ast.Decl
	for _, decl := range src.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.IsExported() {
				decls = append(decls, d)
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR || len(aliases) == 0 {
				continue
			}
			for _, spec := range d.Specs {
				v := spec.(*ast.ValueSpec)
				if v.Type != nil || len(v.Names) != len(v.Values) {
					continue
				}
				for i, name := range v.Names {
					if sig := hostFuncSignature(v.Values[i], aliases); sig != nil && name.IsExported() {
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

func hostFuncSignature(expr ast.Expr, aliases map[string]bool) *ast.FuncType {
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
	pkg, ok := fn.X.(*ast.Ident)
	if !ok || !aliases[pkg.Name] {
		return nil
	}
	sig, _ := inst.Index.(*ast.FuncType)
	return sig
}
