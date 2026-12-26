package xgo

import (
	"fmt"
	"go/constant"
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
	for _, name := range api.Scope().Names() {
		want := api.Scope().Lookup(name)
		if !isDeclaration(want) {
			continue
		}
		got := impl.Scope().Lookup(name)
		if err := checkDeclaration(impl, name, want, got); err != nil {
			return err
		}
	}
	return nil
}

func checkDeclaration(impl *types.Package, name string, want, got types.Object) error {
	if x, ok := want.(*types.Const); ok {
		if y, ok := got.(*types.Const); ok && (x.Val().Kind() != y.Val().Kind() || !constant.Compare(x.Val(), token.EQL, y.Val())) {
			return fmt.Errorf("import %q: declaration %s=%s conflicts with SourcePackage %s=%s", impl.Path(), name, x.Val(), name, y.Val())
		}
	}
	if reflect.TypeOf(want) != reflect.TypeOf(got) || !matchesDeclaration(want, got) {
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
func sameConstraints(a, b *types.TypeParamList) bool {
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
		tv, err := types.Eval(token.NewFileSet(), scope, token.NoPos, "interface{"+expr+"}")
		if err != nil || !types.Identical(tv.Type, y) {
			return false
		}
	}
	return true
}

func matchesDeclaration(want, got types.Object) bool {
	x, y := want.Type(), got.Type()
	a, b := declarationParams(want), declarationParams(got)
	if !sameConstraints(a, b) {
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
				if f, ok := other.(*types.Func); !ok || !matchesType(method.Type(), f.Type(), want.Pkg(), got.Pkg(), a) {
					return false
				}
			}
			x, y = x.Underlying(), y.Underlying()
		}
	}
	return matchesType(x, y, want.Pkg(), got.Pkg(), a)
}

func matchesType(x, y types.Type, api, impl *types.Package, params *types.TypeParamList) bool {
	// Separate checks give local names distinct identities. Resolve the
	// declaration's local names in the implementation's package scope.
	if types.IdenticalIgnoreTags(x, y) || types.TypeString(x, nil) == types.TypeString(y, nil) {
		return true
	}
	if params.Len() > 0 {
		impl = declarationScope(api, impl, params, params)
	}
	expr := types.TypeString(x, types.RelativeTo(api))
	t, err := types.Eval(token.NewFileSet(), impl, token.NoPos, expr)
	return err == nil && types.IdenticalIgnoreTags(t.Type, y)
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
