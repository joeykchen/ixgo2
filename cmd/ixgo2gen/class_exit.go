package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
)

// Exit contracts may be proved from native code or supplied explicitly.
type classExit struct {
	scope, method, code string
	deps                []string
	found, inferred     bool
}

var scopeCallback = types.NewSignatureType(nil, nil, nil, nil, nil, false)

func scopeFunction(fn *ast.FuncDecl, info *types.Info) *types.Func {
	decl, ok := info.Defs[fn.Name].(*types.Func)
	if !ok || fn.Body == nil || fn.Type.TypeParams != nil || decl.Signature().Results().Len() != 0 || !tupleMatches(decl.Signature().Params(), scopeCallback) {
		return nil
	}
	return decl
}

// Reject unknown references instead of silently eliding a replaced helper.
// Only the requested scope's native functions are relevant, not every
// imported helper from the same file.
func (e *classExit) inspect(fn *ast.FuncDecl, info *types.Info) error {
	if fn.Recv != nil || fn.Name.Name != e.scope {
		return nil
	}
	decl := scopeFunction(fn, info)
	if decl == nil {
		return fmt.Errorf("scoped exit %s: expected a source function taking func()", e.scope)
	}
	e.found = true
	for node := range ast.Preorder(fn.Body) {
		id, ok := node.(*ast.Ident)
		if !ok || info.Defs[id] != nil || id.Name == "_" {
			continue
		}
		switch obj := info.Uses[id].(type) {
		case nil:
			return fmt.Errorf("scoped exit %s: unresolved reference %s", e.scope, id)
		case *types.Func:
			if obj.Pkg() == nil || obj.Pkg() == decl.Pkg() || obj.Parent() != obj.Pkg().Scope() {
				return fmt.Errorf("scoped exit %s: unsupported dependency %s", e.scope, id)
			}
			e.deps = append(e.deps, symbolKey(obj.Pkg(), obj.Name()))
		case *types.Var:
			if obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope() {
				return fmt.Errorf("scoped exit %s: variable dependency %s", e.scope, id)
			}
		}
	}
	return nil
}

// Explicit assertions are configuration errors when a binding is missing.
// A proof only enables an optimization and must not expand the host API.
func (e classExit) validate(pkg *types.Package, c *classExport, g *generator) error {
	if !e.found {
		return fmt.Errorf("scoped exit %s: expected a selected source function", e.scope)
	}
	for _, dep := range e.deps {
		if !g.seen[dep] {
			return fmt.Errorf("scoped exit %s: missing native dependency %s", e.scope, dep)
		}
	}
	code, ok := pkg.Scope().Lookup(e.code).(*types.Const)
	if !ok || !types.Identical(code.Type().Underlying(), types.Typ[types.Int]) {
		return fmt.Errorf("scoped exit %s: expected typed int constant %s", e.scope, e.code)
	}
	for _, base := range []string{c.root, c.base} {
		n := types.NewPointer(pkg.Scope().Lookup(base).Type())
		method, _, _ := types.LookupFieldOrMethod(n, true, pkg, e.method)
		fn, ok := method.(*types.Func)
		if !ok || !tupleMatches(fn.Signature().Params(), code.Type()) || fn.Signature().Results().Len() != 0 || !g.seen[e.key(pkg, base)] {
			return fmt.Errorf("scoped exit %s: expected bound method %s.%s taking %s", e.scope, base, e.method, code.Type())
		}
	}
	return nil
}

func (e classExit) key(pkg *types.Package, base string) string {
	return symbolKey(pkg, objectSymbol(objectBinding{}, base, e.method))
}

func (c *classExport) emitExits(g *generator) error {
	if c == nil || len(c.exits) == 0 {
		return nil
	}
	pkg := g.packages[c.path]
	var active []classExit
	var deps []string
	for _, exit := range c.exits {
		if err := exit.validate(pkg, c, g); err != nil {
			if exit.inferred {
				continue
			}
			return err
		}
		active = append(active, exit)
		deps = append(deps, exit.deps...)
	}
	g.wrappers.WriteString(`
// ScopedExits captures the original bindings before any extension overrides.
func ScopedExits(b ixgo2.Bindings) []ixgo2.ScopedExit {
`)
	if len(active) == 0 {
		g.wrappers.WriteString("return nil\n}\n")
		return nil
	}
	slices.Sort(deps)
	fmt.Fprintf(&g.wrappers, "return ixgo2.DefaultScopedExits(b, %#v,\n", slices.Compact(deps))
	framework, classes := g.importAlias(pkg), c.importAlias(g)
	for _, exit := range active {
		for _, receiver := range []struct{ base, wrapper string }{{c.root, c.root}, {c.base, c.wrapper}} {
			fmt.Fprintf(&g.wrappers, `ixgo2.ScopedExit{Scope:%q, Exit:%q, Code:int(%s.%s), Unconditional:true, Valid:func(v any)bool{p,_:=v.(*%s.%s);return p!=nil}},
`, symbolKey(pkg, exit.scope), exit.key(pkg, receiver.base), framework, exit.code, classes, receiver.wrapper)
		}
	}
	g.wrappers.WriteString(")\n}\n")
	return nil
}
