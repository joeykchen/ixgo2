package main

import (
	"go/token"
	"go/types"
	"strings"
)

// Look only in the framework and its own directly imported internal packages.
// Importing type information here never grants a package to scripts.
func (exports exportFiles) classHooks(pkg *types.Package, work types.Type, explicit string) string {
	if explicit == "-" {
		return ""
	}
	if explicit != "" {
		return explicit
	}
	d := exports.declarations(pkg.Path())
	if d.incomplete {
		return ""
	}
	packages := []*types.Package{pkg}
	for _, path := range d.internal {
		dep, err := exports.Import(path)
		if err != nil {
			return ""
		}
		packages = append(packages, dep)
	}
	var prefix string
	for _, scope := range packages {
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
		t := obj.Type()
		iface, ok := t.Underlying().(*types.Interface)
		if !ok || !iface.IsMethodSet() || iface.NumMethods() == 0 || iface.NumMethods() > 2 {
			continue
		}
		if hasTypeParams(t) {
			instance, err := types.Instantiate(nil, t, []types.Type{work}, true)
			if err != nil {
				continue
			}
			iface = instance.Underlying().(*types.Interface)
		}
		first := iface.Method(0)
		text := types.Typ[types.String]
		if iface.NumMethods() == 1 {
			if p, ok := strings.CutSuffix(first.Name(), "FieldPtr"); ok && token.IsExported(p) && hookSignature(first, anyType, text) {
				found[p] |= fieldHook
			}
			continue
		}
		// go/types orders the methods of an interface by unique ID.
		second := iface.Method(1)
		if p, ok := strings.CutSuffix(first.Name(), "ClassName"); ok && token.IsExported(p) &&
			second.Name() == p+"CloneMain" && hookSignature(first, text) && hookSignature(second, nil, work) {
			found[p] |= cloneHook
		}
		if p, ok := strings.CutSuffix(first.Name(), "GroupClass"); ok && token.IsExported(p) &&
			second.Name() == p+"SetGroup" && hookSignature(first, text, text) && hookSignature(second, nil, text, types.NewSlice(work)) {
			found[p] |= groupHook
		}
	}
	return found
}

func hookSignature(m *types.Func, result types.Type, params ...types.Type) bool {
	s := m.Signature()
	if s.Variadic() || !tupleMatches(s.Params(), params...) {
		return false
	}
	if result == nil {
		return s.Results().Len() == 0
	}
	return tupleMatches(s.Results(), result)
}
