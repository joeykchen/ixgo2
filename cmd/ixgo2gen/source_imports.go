package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/module"
)

type interfaceAssertion struct {
	from, to *types.Interface
}

func internalPackage(p string) bool {
	return strings.Contains("/"+p+"/", "/internal/")
}

// Keep import-only grants and explicit bindings intact. Only the direct
// dependencies of files selected for interpretation participate in discovery.
func (m *manifest) bindSourceImports(root string, exports exportFiles, roots ...string) error {
	explicit := make(map[string]bool)
	for _, p := range m.importPaths(roots) {
		explicit[p] = true
	}
	files := make(map[string][]*ast.File)
	imports := make(map[string]bool)
	for _, group := range m.Bindings {
		for _, name := range group.SourceFiles {
			src, err := exports.Script(group.Path, name)
			if err != nil {
				return fmt.Errorf("%s: %w", group.Path, err)
			}
			files[group.Path] = append(files[group.Path], src.Tree)
			for _, spec := range src.Tree.Imports {
				p, err := strconv.Unquote(spec.Path.Value)
				if err != nil || module.CheckImportPath(p) != nil {
					return fmt.Errorf("%s: invalid import path %s", name, spec.Path.Value)
				}
				if p != "unsafe" {
					imports[p] = true
				}
			}
		}
	}
	paths := slices.Sorted(maps.Keys(imports))
	if _, err := exports.Resolve(root, paths); err != nil {
		return err
	}

	// Check the imports strictly. Other names local to the source package
	// may come from files outside the selection or from generated bindings.
	for _, p := range paths {
		if _, err := exports.Import(p); err != nil {
			return err
		}
		// Internal helpers are bound below for the VM. Only an explicit
		// package selection should also make them importable by scripts.
		if !internalPackage(p) {
			if err := exports.publish(p); err != nil {
				return err
			}
		}
	}
	cfg := types.Config{Importer: exports, Sizes: exports.Sizes, Error: func(error) {}}
	builtins := make(builtinIndex)
	names := make(map[string][]string)
	m.localCalls = make(map[string][]string, len(files))
	m.assertions = nil
	for _, p := range slices.Sorted(maps.Keys(files)) {
		info := &types.Info{
			Uses:  make(map[*ast.Ident]types.Object),
			Types: make(map[ast.Expr]types.TypeAndValue),
		}
		var exits []classExit
		classes := m.classes != nil && p == m.classes.path
		if classes {
			exits = m.classes.exits
			info.Defs = make(map[*ast.Ident]types.Object)
		}
		_, _ = cfg.Check(p, exports.Positions, files[p], info)
		if classes && len(exits) == 0 && slices.Contains(roots, p) {
			m.classes.inferExits(exports, files[p], info)
			exits = m.classes.exits
		}
		if err := m.inspectSource(p, files[p], info, exits); err != nil {
			return err
		}
		for _, obj := range info.Uses {
			fn, ok := obj.(*types.Func)
			if !ok || !fn.Exported() || fn.Pkg() == nil || fn.Parent() != fn.Pkg().Scope() {
				continue
			}
			dep := fn.Pkg().Path()
			if imports[dep] && !explicit[dep] && !builtins.isBuiltin(fn.Pkg(), fn.Name()) {
				names[dep] = append(names[dep], fn.Name())
			}
		}
	}
	for _, p := range slices.Sorted(maps.Keys(names)) {
		slices.Sort(names[p])
		m.Bindings = append(m.Bindings, packageBindings{Path: p, Names: slices.Compact(names[p])})
	}
	return nil
}

func (m *manifest) inspectSource(path string, files []*ast.File, info *types.Info, exits []classExit) error {
	names := make(map[string]bool)
	for _, file := range files {
		for node := range ast.Preorder(file) {
			switch expr := node.(type) {
			case *ast.FuncDecl:
				for j := range exits {
					if err := exits[j].inspect(expr, info); err != nil {
						return err
					}
				}
			case *ast.CallExpr:
				// Native functions in sibling files are unresolved. Shadowing
				// locals and parameters already have a Uses entry.
				if id, ok := ast.Unparen(expr.Fun).(*ast.Ident); ok && id.IsExported() && info.Uses[id] == nil {
					names[id.Name] = true
				}
			case *ast.TypeAssertExpr:
				src, dst := info.TypeOf(expr.X), info.TypeOf(expr.Type)
				if src == nil || dst == nil {
					continue
				}
				// An assertion from any alone does not identify a receiver.
				from, _ := src.Underlying().(*types.Interface)
				to, _ := dst.Underlying().(*types.Interface)
				if from != nil && !from.Empty() && to != nil && !to.Empty() {
					m.assertions = append(m.assertions, interfaceAssertion{from, to})
				}
			}
		}
	}
	m.localCalls[path] = slices.Sorted(maps.Keys(names))
	return nil
}
