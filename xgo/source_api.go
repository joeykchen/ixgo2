package xgo

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"reflect"
	"slices"

	"github.com/goplus/gogen"
)

// Validate the public subset of the final scope, including any native
// bindings and patches. XGo adds synthetic overloads to imported packages.
func checkSourceAPI(impl, api *types.Package) error {
	if api == nil {
		return nil
	}
	check := sourceCheck{api: api, impl: impl, seen: make(map[string]bool)}
	for _, name := range api.Scope().Names() {
		want := api.Scope().Lookup(name)
		if !isDeclaration(want) {
			continue
		}
		got := impl.Scope().Lookup(name)
		if err := check.checkDeclaration(impl, name, want, got); err != nil {
			return err
		}
	}
	return nil
}

type sourceCheck struct {
	api, impl *types.Package
	seen      map[string]bool
}

func (c *sourceCheck) checkDeclaration(impl *types.Package, name string, want, got types.Object) error {
	if x, ok := want.(*types.Const); ok {
		if y, ok := got.(*types.Const); ok && (x.Val().Kind() != y.Val().Kind() || !constant.Compare(x.Val(), token.EQL, y.Val())) {
			return fmt.Errorf("import %q: declaration %s=%s conflicts with SourcePackage %s=%s", impl.Path(), name, x.Val(), name, y.Val())
		}
	}
	if reflect.TypeOf(want) != reflect.TypeOf(got) || !c.matchesDeclaration(want, got) {
		return fmt.Errorf("import %q: declaration %v conflicts with SourcePackage %v", impl.Path(), want, got)
	}
	return nil
}

func isDeclaration(obj types.Object) bool {
	if f, ok := obj.(*types.Func); ok {
		if _, synthetic := gogen.CheckFuncEx(f.Signature()); synthetic {
			return false
		}
	}
	return obj.Exported()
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
func declarationScope(api, impl *types.Package, a, b *types.TypeParamList) *types.Package {
	pkg := types.NewPackage(impl.Path(), impl.Name())
	for i := range a.Len() {
		pkg.Scope().Insert(types.NewTypeName(token.NoPos, pkg, a.At(i).Obj().Name(), b.At(i)))
	}
	for _, name := range api.Scope().Names() {
		if obj, ok := impl.Scope().Lookup(name).(*types.TypeName); ok {
			pkg.Scope().Insert(obj)
		}
	}
	return pkg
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
		api := a.At(i).Obj().Pkg()
		if scope == nil {
			scope = declarationScope(api, b.At(i).Obj().Pkg(), a, b)
		}
		expr := types.TypeString(x, types.RelativeTo(api))
		resolved := c.resolveType(scope, "interface{"+expr+"}")
		if resolved == nil || !types.Identical(resolved, y) {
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
	if a.Len() > 0 {
		// Instantiating both sides also binds fresh method receiver parameters.
		args := make([]types.Type, a.Len())
		for i := range args {
			args[i] = a.At(i)
		}
		x, _ = types.Instantiate(nil, x, args, false)
		y, _ = types.Instantiate(nil, y, args, false)
	}
	if o, ok := want.(*types.TypeName); ok {
		if o.IsAlias() != got.(*types.TypeName).IsAlias() {
			return false
		}
		if o.IsAlias() {
			x, y = types.Unalias(x), types.Unalias(y)
		} else if n, ok := x.(*types.Named); ok {
			for method := range n.Methods() {
				if !isDeclaration(method) {
					continue
				}
				_, pointer := method.Signature().Recv().Type().(*types.Pointer)
				other, _, _ := types.LookupFieldOrMethod(y, pointer, nil, method.Name())
				if f, ok := other.(*types.Func); !ok || !c.matchesType(method.Type(), f.Type(), want.Pkg(), got.Pkg(), a) {
					return false
				}
			}
			x, y = x.Underlying(), y.Underlying()
		}
	}
	return c.matchesType(x, y, want.Pkg(), got.Pkg(), a)
}

func (c *sourceCheck) matchesType(x, y types.Type, api, impl *types.Package, params *types.TypeParamList) bool {
	// Separate checks give local names distinct identities. Resolve the
	// declaration's local names in the implementation's package scope.
	if types.IdenticalIgnoreTags(x, y) {
		return true
	}
	scope := declarationScope(api, impl, params, params)
	expr := types.TypeString(x, types.RelativeTo(api))
	resolved := c.resolveType(scope, expr)
	return resolved != nil && types.IdenticalIgnoreTags(resolved, y)
}

// Use the checker's name bindings to follow private types reached by the
// public API. Mark them before descending through recursive definitions.
func (c *sourceCheck) resolveType(scope *types.Package, expr string) types.Type {
	fset := token.NewFileSet()
	node, err := parser.ParseExprFrom(fset, "declaration", expr, 0)
	if err != nil {
		return nil
	}
	info := types.Info{Types: make(map[ast.Expr]types.TypeAndValue), Uses: make(map[*ast.Ident]types.Object)}
	if types.CheckExpr(fset, scope, token.NoPos, node, &info) != nil {
		return nil
	}
	for _, obj := range info.Uses {
		actual, ok := obj.(*types.TypeName)
		if !ok || actual.Exported() || actual != c.impl.Scope().Lookup(actual.Name()) || c.seen[actual.Name()] {
			continue
		}
		c.seen[actual.Name()] = true
		want, ok := c.api.Scope().Lookup(actual.Name()).(*types.TypeName)
		if !ok || !c.matchesDeclaration(want, actual) {
			return nil
		}
	}
	return info.TypeOf(node)
}

// Report a stable filename without exposing host source in diagnostics.
func differingFile(a, b map[string]string) string {
	for _, name := range sourceNames(a, b) {
		x, left := a[name]
		y, right := b[name]
		if left != right || x != y {
			return name
		}
	}
	return ""
}

func sourceNames(files ...map[string]string) []string {
	set := make(map[string]struct{})
	for _, source := range files {
		for name := range source {
			set[name] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(set))
}
