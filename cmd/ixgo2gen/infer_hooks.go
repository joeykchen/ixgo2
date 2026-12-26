package main

import (
	"go/token"
	"go/types"
	"strings"
)

// Look only in the framework and its own directly imported internal packages.
// Importing type information here never grants a package to scripts.
func (exports exportFiles) inferHooks(pkg *types.Package, work types.Type) string {
	scopes := map[string]bool{pkg.Path(): true}
	for _, name := range exports.GoFiles[pkg.Path()] {
		src, err := exports.Source(pkg.Path(), name, "")
		if err != nil {
			return ""
		}
		for _, spec := range src.Tree.Imports {
			_, path := sourceImportName(spec, pkg)
			if strings.HasPrefix(path, pkg.Path()+"/internal/") {
				scopes[path] = true
			}
		}
	}
	var prefix string
	for path := range scopes {
		scope, err := exports.Import(path)
		if err != nil {
			return ""
		}
		for p, bits := range hookSets(scope, work) {
			if bits != allHooks {
				continue
			}
			if prefix != "" && prefix != p {
				return ""
			}
			prefix = p
		}
	}
	return prefix
}

const (
	fieldHook = 1 << iota
	cloneHook
	groupHook
	allHooks = fieldHook | cloneHook | groupHook
)

// A single similarly named method is insufficient. Require the complete
// field, clone and group interfaces in one package with a common prefix.
func hookSets(pkg *types.Package, work types.Type) map[string]int {
	found := make(map[string]int)
	for _, obj := range exportedObjects[*types.TypeName](pkg) {
		t := types.Unalias(obj.Type())
		if iface, ok := t.Underlying().(*types.Interface); !ok || !iface.IsMethodSet() || iface.NumMethods() == 0 || iface.NumMethods() > 2 {
			continue
		}
		if n, ok := t.(*types.Named); ok && n.TypeParams().Len() > 0 && n.TypeArgs().Len() == 0 {
			var err error
			t, err = types.Instantiate(nil, n, []types.Type{work}, true)
			if err != nil {
				continue
			}
		}
		iface := t.Underlying().(*types.Interface)
		first := iface.Method(0)
		match := func(m *types.Func, params, results []types.Type) bool {
			s := m.Signature()
			return !s.Variadic() && tupleMatches(s.Params(), params...) && tupleMatches(s.Results(), results...)
		}
		text := []types.Type{types.Typ[types.String]}
		if iface.NumMethods() == 1 {
			if p, ok := strings.CutSuffix(first.Name(), "FieldPtr"); ok && token.IsExported(p) && match(first, text, []types.Type{anyType}) {
				found[p] |= fieldHook
			}
			continue
		}
		second := iface.Method(1)
		if p, ok := strings.CutSuffix(first.Name(), "ClassName"); ok && token.IsExported(p) && second.Name() == p+"CloneMain" && match(first, nil, text) && match(second, []types.Type{work}, nil) {
			found[p] |= cloneHook
		}
		if p, ok := strings.CutSuffix(first.Name(), "GroupClass"); ok && token.IsExported(p) && second.Name() == p+"SetGroup" && match(first, text, text) && match(second, []types.Type{types.Typ[types.String], types.NewSlice(work)}, nil) {
			found[p] |= groupHook
		}
	}
	return found
}
