package main

import (
	"go/ast"
	"go/build/constraint"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// Export data can omit declarations that shadow predeclared names. Scan
// the target's files once for both source projection and value discovery.
type declarationIndex struct {
	funcs      valueDecls
	shadowed   map[string]bool
	internal   []string // direct imports under the package's internal directory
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
	internal := path + "/internal"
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
				d.recordSpecs(internal, x.Specs)
			}
		}
	}
	slices.Sort(d.internal)
	d.internal = slices.Compact(d.internal)
	exports.decls[path] = d
	return d
}

func (d *declarationIndex) recordSpecs(internal string, specs []ast.Spec) {
	for _, spec := range specs {
		switch x := spec.(type) {
		case *ast.ImportSpec:
			if p, err := strconv.Unquote(x.Path.Value); err == nil && (p == internal || strings.HasPrefix(p, internal+"/")) {
				d.internal = append(d.internal, p)
			}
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

// Resolve private declarations in the original target package. Go list
// already checked it, so keep every declaration but skip unrelated bodies.
// Never modify the trees shared with source projection and emission.
type nativeSource struct {
	*types.Info
	pkg    *types.Package
	bodies map[*types.Func]*ast.BlockStmt
}

// Cache source checks within one analysis. A missing or target-specific
// implementation must never gain authority from a broader selection.
type sourceLookup func(string) *nativeSource

func (exports exportFiles) sourcesFor(keep func(*ast.FuncDecl) bool) sourceLookup {
	sources := make(map[string]*nativeSource)
	return func(path string) *nativeSource {
		if _, ok := sources[path]; !ok {
			sources[path] = exports.nativeBodies(path, keep)
		}
		return sources[path]
	}
}

func callStatement(stmt ast.Stmt) *ast.CallExpr {
	x, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, _ := ast.Unparen(x.X).(*ast.CallExpr)
	return call
}

func (exports exportFiles) nativeBodies(path string, keep func(*ast.FuncDecl) bool) *nativeSource {
	var files []*ast.File
	var candidates []*ast.FuncDecl
	for _, name := range exports.GoFiles[path] {
		src, err := exports.Source(path, name, "")
		if err != nil {
			return nil
		}
		file := *src.Tree
		file.Decls = slices.Clone(file.Decls)
		portable := portableBody(name, &file)
		for i, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Type.TypeParams != nil || fn.Name.Name == "init" {
				continue
			}
			if portable && fn.Name.IsExported() && !compilerDirective(fn) && keep(fn) {
				candidates = append(candidates, fn)
				continue
			}
			signature := *fn
			signature.Body = nil
			file.Decls[i] = &signature
		}
		files = append(files, &file)
	}
	if len(candidates) == 0 {
		return nil
	}
	info := &types.Info{
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: exports, Sizes: exports.Sizes, DisableUnusedImportCheck: true}
	pkg, err := cfg.Check(path, exports.Positions, files, info)
	if err != nil {
		return nil
	}
	s := &nativeSource{info, pkg, make(map[*types.Func]*ast.BlockStmt)}
	for _, fn := range candidates {
		s.bodies[info.Defs[fn.Name].(*types.Func)] = fn.Body
	}
	return s
}

// A native launcher can run on a different target from its scripts.
// Do not assume a target-specific implementation is the one it linked.
func portableBody(name string, file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, line := range group.List {
			if constraint.IsGoBuild(line.Text) || constraint.IsPlusBuild(line.Text) {
				return false
			}
		}
	}
	// With no platform selected, MatchSource rejects GOOS/GOARCH suffixes.
	ok, _ := (sourcefs.Context{}).MatchSource(name, nil)
	return ok
}
