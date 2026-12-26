package main

import (
	"go/ast"
	"go/types"
)

// Export data can omit declarations that shadow predeclared names. Scan
// the target's files once for both source projection and value discovery.
type declarationIndex struct {
	funcs      valueDecls
	shadowed   map[string]bool
	incomplete bool
}

type valueDecls map[string]valueDecl

type valueDecl struct {
	*ast.FuncDecl
	imports []*ast.ImportSpec
}

func (exports exportFiles) valueDecls(path string) valueDecls {
	return exports.declarations(path).funcs
}

func (exports exportFiles) declarations(path string) declarationIndex {
	if d, ok := exports.decls[path]; ok {
		return d
	}
	d := declarationIndex{funcs: make(valueDecls)}
	for _, name := range exports.GoFiles[path] {
		src, err := exports.Source(path, name, "")
		if err != nil {
			d.incomplete = true
			continue
		}
		for _, decl := range src.Tree.Decls {
			switch x := decl.(type) {
			case *ast.FuncDecl:
				key := x.Name.Name
				if x.Recv != nil {
					key = receiverName(x.Recv) + "." + key
				} else {
					d.record(x.Name)
				}
				if x.Body != nil {
					d.funcs[key] = valueDecl{x, src.Tree.Imports}
				}
			case *ast.GenDecl:
				d.recordSpecs(x.Specs)
			}
		}
	}
	exports.decls[path] = d
	return d
}

func (d *declarationIndex) recordSpecs(specs []ast.Spec) {
	for _, spec := range specs {
		switch x := spec.(type) {
		case *ast.TypeSpec:
			d.record(x.Name)
		case *ast.ValueSpec:
			for _, id := range x.Names {
				d.record(id)
			}
		}
	}
}

func (d *declarationIndex) record(id *ast.Ident) {
	if types.Universe.Lookup(id.Name) != nil {
		if d.shadowed == nil {
			d.shadowed = make(map[string]bool)
		}
		d.shadowed[id.Name] = true
	}
}

func (d declarationIndex) predeclared(name string) bool {
	return !d.incomplete && !d.shadowed[name]
}
