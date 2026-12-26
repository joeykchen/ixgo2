package xgo

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"reflect"

	"github.com/goplus/gogen"
)

// Validate the public subset of the final scope, including any native
// bindings and patches. XGo adds synthetic overloads to imported packages.
func checkSourceAPI(impl, api *types.Package) error {
	if api == nil {
		return nil
	}
	c := sourceCheck{api: api, impl: impl}
	for _, name := range api.Scope().Names() {
		want := api.Scope().Lookup(name)
		if !isDeclaration(want) {
			continue
		}
		if err := c.checkDeclaration(want); err != nil {
			return err
		}
	}
	return nil
}

type sourceCheck struct {
	api, impl *types.Package
	base      *types.Package
	seen      map[types.Object]bool // Private types reached by the public API.
}

func (c *sourceCheck) checkDeclaration(want types.Object) error {
	name := want.Name()
	got := c.impl.Scope().Lookup(name)
	if x, ok := want.(*types.Const); ok {
		if y, ok := got.(*types.Const); ok && (x.Val().Kind() != y.Val().Kind() || !constant.Compare(x.Val(), token.EQL, y.Val())) {
			return fmt.Errorf("import %q: declaration %s=%s conflicts with SourcePackage %s=%s", c.impl.Path(), name, x.Val(), name, y.Val())
		}
	}
	if reflect.TypeOf(want) != reflect.TypeOf(got) || !c.matchesDeclaration(want, got) {
		return fmt.Errorf("import %q: declaration %v conflicts with SourcePackage %v", c.impl.Path(), want, got)
	}
	return nil
}

func isDeclaration(obj types.Object) bool {
	if !obj.Exported() {
		return false
	}
	if f, ok := obj.(*types.Func); ok {
		_, synthetic := gogen.CheckFuncEx(f.Signature())
		return !synthetic
	}
	return true
}

// Variables may have instantiated generic types without declaring parameters.
func declarationParams(obj types.Object) *types.TypeParamList {
	switch obj.(type) {
	case *types.TypeName, *types.Func:
		if t, ok := obj.Type().(interface{ TypeParams() *types.TypeParamList }); ok {
			return t.TypeParams()
		}
	}
	return nil
}

// Resolve declaration names against the implementation without changing either
// package. Parameters shadow package names and correspond by position.
func (c *sourceCheck) scope(a, b *types.TypeParamList) *types.Package {
	if a.Len() == 0 && c.base != nil {
		return c.base
	}
	pkg := types.NewPackage(c.impl.Path(), c.impl.Name())
	if a.Len() == 0 {
		// Non-generic declarations share one scope for the whole check.
		for _, name := range c.api.Scope().Names() {
			c.bindType(pkg.Scope(), name)
		}
		c.base = pkg
	}
	for i := range a.Len() {
		pkg.Scope().Insert(types.NewTypeName(token.NoPos, pkg, a.At(i).Obj().Name(), b.At(i)))
	}
	return pkg
}

func (c *sourceCheck) bindType(scope *types.Scope, name string) {
	want, got := c.typeDeclarations(name)
	if want == nil {
		return
	}
	if got == nil {
		// A missing local type must not resolve to a predeclared name.
		got = want
	}
	scope.Insert(got) // Type parameters already in scope take precedence.
}

func (c *sourceCheck) typeDeclarations(name string) (want, got *types.TypeName) {
	want, _ = c.api.Scope().Lookup(name).(*types.TypeName)
	got, _ = c.impl.Scope().Lookup(name).(*types.TypeName)
	return want, got
}

// Compare type sets directly, resolving local and dependent terms only when needed.
func (c *sourceCheck) sameConstraints(a, b *types.TypeParamList) bool {
	if a.Len() != b.Len() {
		return false
	}
	var scope *types.Package
	for i := range a.Len() {
		x, y := a.At(i).Underlying(), b.At(i).Underlying()
		if types.Identical(x, y) {
			continue
		}
		if scope == nil {
			scope = c.scope(a, b)
		}
		expr := c.typeExpr(scope, x)
		if !c.matchesResolved(scope, "interface{"+expr+"}", y, false) {
			return false
		}
	}
	return true
}

func (c *sourceCheck) matchesDeclaration(want, got types.Object) bool {
	x, y := want.Type(), got.Type()
	a, b := declarationParams(want), declarationParams(got)
	if !c.sameConstraints(a, b) {
		return false
	}
	// Instantiating both sides also binds fresh method receiver parameters.
	x = instantiateDeclaration(x, a)
	y = instantiateDeclaration(y, a)
	o, isType := want.(*types.TypeName)
	if !isType {
		return c.matchesType(x, y, a)
	}
	if o.IsAlias() != got.(*types.TypeName).IsAlias() {
		return false
	}
	n, named := x.(*types.Named)
	if o.IsAlias() || !named {
		return c.matchesType(types.Unalias(x), types.Unalias(y), a)
	}
	for method := range n.Methods() {
		if !isDeclaration(method) {
			continue
		}
		_, pointer := method.Signature().Recv().Type().(*types.Pointer)
		other, _, _ := types.LookupFieldOrMethod(y, pointer, nil, method.Name())
		if f, ok := other.(*types.Func); !ok || !c.matchesType(method.Type(), f.Type(), a) {
			return false
		}
	}
	return c.matchesType(x.Underlying(), y.Underlying(), a)
}

func instantiateDeclaration(t types.Type, params *types.TypeParamList) types.Type {
	if params.Len() == 0 {
		return t
	}
	args := make([]types.Type, params.Len())
	for i := range args {
		args[i] = params.At(i)
	}
	instantiated, _ := types.Instantiate(nil, t, args, false)
	return instantiated
}

func (c *sourceCheck) matchesType(x, y types.Type, params *types.TypeParamList) bool {
	// Separate checks give local names distinct identities. Resolve the
	// declaration's local names in the implementation's package scope.
	if types.IdenticalIgnoreTags(x, y) {
		return true
	}
	scope := c.scope(params, params)
	return c.matchesResolved(scope, c.typeExpr(scope, x), y, true)
}

func (c *sourceCheck) matchesResolved(scope *types.Package, expr string, want types.Type, ignoreTags bool) bool {
	resolved := c.resolveType(scope, expr)
	if resolved == nil {
		return false
	}
	if ignoreTags {
		return types.IdenticalIgnoreTags(resolved, want)
	}
	return types.Identical(resolved, want)
}

// A manually supplied declaration may import other packages. Resolve their
// paths against the implementation, even when source aliases differ.
func (c *sourceCheck) typeExpr(scope *types.Package, t types.Type) string {
	return types.TypeString(t, func(p *types.Package) string {
		if p == c.api {
			return ""
		}
		for _, dep := range c.impl.Imports() {
			if dep.Path() == p.Path() {
				p = dep
				break
			}
		}
		for name := "_" + p.Name(); ; name += "_" {
			// Generic scopes bind local names only after parsing the expression.
			if scope != c.base && c.api.Scope().Lookup(name) != nil {
				continue
			}
			old := scope.Scope().Insert(types.NewPkgName(token.NoPos, scope, name, p))
			if ref, ok := old.(*types.PkgName); old == nil || ok && ref.Imported() == p {
				return name
			}
		}
	})
}

// Use the checker's name bindings to follow private types reached by the
// public API. Mark them before descending through recursive definitions.
func (c *sourceCheck) resolveType(scope *types.Package, expr string) types.Type {
	fset := token.NewFileSet()
	node, err := parser.ParseExprFrom(fset, "declaration", expr, 0)
	if err != nil {
		return nil
	}
	if scope != c.base {
		// Generic scopes need only the local names in this expression.
		ast.Inspect(node, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				c.bindType(scope.Scope(), id.Name)
			}
			return true
		})
	}
	info := types.Info{Types: make(map[ast.Expr]types.TypeAndValue), Uses: make(map[*ast.Ident]types.Object)}
	if types.CheckExpr(fset, scope, token.NoPos, node, &info) != nil {
		return nil
	}
	for _, obj := range info.Uses {
		if obj.Exported() || c.seen[obj] {
			continue
		}
		want, got := c.typeDeclarations(obj.Name())
		if want == nil || got != obj {
			continue
		}
		if c.seen == nil {
			c.seen = make(map[types.Object]bool)
		}
		c.seen[obj] = true
		if !c.matchesDeclaration(want, obj) {
			return nil
		}
	}
	return info.TypeOf(node)
}

// Report a stable filename without exposing host source in diagnostics.
func differingFile(a, b map[string]string) string {
	var first string
	var found bool
	scan := func(left, right map[string]string) {
		for name, text := range left {
			other, ok := right[name]
			if (!ok || text != other) && (!found || name < first) {
				first, found = name, true
			}
		}
	}
	scan(a, b)
	scan(b, a)
	return first
}
