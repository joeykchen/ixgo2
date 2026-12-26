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

func scopeFunction(fn *ast.FuncDecl, info *types.Info) *types.Func {
	decl, ok := info.Defs[fn.Name].(*types.Func)
	void := types.NewSignatureType(nil, nil, nil, nil, nil, false)
	if !ok || fn.Body == nil || fn.Type.TypeParams != nil || decl.Signature().Results().Len() != 0 || !tupleMatches(decl.Signature().Params(), void) {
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

func (c *classExport) emitExits(g *generator) error {
	if c == nil || len(c.exits) == 0 {
		return nil
	}
	pkg := g.packages[c.path]
	var deps []string
	for _, exit := range c.exits {
		if !exit.found {
			return fmt.Errorf("scoped exit %s: expected a selected source function", exit.scope)
		}
		for _, dep := range exit.deps {
			if !g.seen[dep] {
				return fmt.Errorf("scoped exit %s: missing native dependency %s", exit.scope, dep)
			}
			deps = append(deps, dep)
		}
	}
	slices.Sort(deps)
	fmt.Fprintf(&g.wrappers, `
// ScopedExits captures the original bindings before any extension overrides.
func ScopedExits(b ixgo2.Bindings) []ixgo2.ScopedExit {
 return ixgo2.DefaultScopedExits(b, %#v,
`, slices.Compact(deps))
	framework, classes := g.importAlias(pkg), c.importAlias(g)
	for _, exit := range c.exits {
		code, ok := pkg.Scope().Lookup(exit.code).(*types.Const)
		if !ok || !types.Identical(code.Type().Underlying(), types.Typ[types.Int]) {
			return fmt.Errorf("scoped exit %s: expected typed int constant %s", exit.scope, exit.code)
		}
		for _, receiver := range []struct{ base, wrapper string }{{c.root, c.root}, {c.base, c.wrapper}} {
			n := types.NewPointer(pkg.Scope().Lookup(receiver.base).Type())
			method, _, _ := types.LookupFieldOrMethod(n, true, pkg, exit.method)
			fn, ok := method.(*types.Func)
			key := symbolKey(pkg, objectSymbol(objectBinding{}, receiver.base, exit.method))
			if !ok || !tupleMatches(fn.Signature().Params(), code.Type()) || fn.Signature().Results().Len() != 0 || !g.seen[key] {
				return fmt.Errorf("scoped exit %s: expected bound method %s.%s taking %s", exit.scope, receiver.base, exit.method, code.Type())
			}
			fmt.Fprintf(&g.wrappers, `ixgo2.ScopedExit{Scope:%q, Exit:%q, Code:int(%s.%s), Unconditional:true, Valid:func(v any)bool{p,_:=v.(*%s.%s);return p!=nil}},
`, symbolKey(pkg, exit.scope), key, framework, exit.code, classes, receiver.wrapper)
		}
	}
	g.wrappers.WriteString(")\n}\n")
	return nil
}
