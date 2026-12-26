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
		if x, ok := want.(*types.Const); ok {
			if y, ok := got.(*types.Const); ok && (x.Val().Kind() != y.Val().Kind() || !constant.Compare(x.Val(), token.EQL, y.Val())) {
				return fmt.Errorf("import %q: declaration %s=%s conflicts with SourcePackage %s=%s", impl.Path(), name, x.Val(), name, y.Val())
			}
		}
		if reflect.TypeOf(want) != reflect.TypeOf(got) || !matchesDeclaration(want, got) {
			return fmt.Errorf("import %q: declaration %v conflicts with SourcePackage %v", impl.Path(), want, got)
		}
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

type genericDeclaration interface {
	types.Type
	TypeParams() *types.TypeParamList
}

func typeArguments(p *types.TypeParamList) []types.Type {
	args := make([]types.Type, p.Len())
	for i := range args {
		args[i] = p.At(i)
	}
	return args
}

// Compare the type sets, including constraints that mention earlier parameters
// or local named types. Resolve those names in a private scope so the checked
// packages remain immutable.
func sameConstraints(a, b *types.TypeParamList) bool {
	var scope *types.Package
	for i := range a.Len() {
		x, y := a.At(i).Underlying(), b.At(i).Underlying()
		if types.Identical(x, y) {
			continue
		}
		api, impl := a.At(i).Obj().Pkg(), b.At(i).Obj().Pkg()
		if scope == nil {
			scope = types.NewPackage(impl.Path(), impl.Name())
			for j := range a.Len() {
				scope.Scope().Insert(types.NewTypeName(token.NoPos, scope, a.At(j).Obj().Name(), b.At(j)))
			}
			for _, name := range api.Scope().Names() {
				if obj, ok := impl.Scope().Lookup(name).(*types.TypeName); ok {
					scope.Scope().Insert(obj)
				}
			}
		}
		expr := types.TypeString(x, types.RelativeTo(api))
		tv, err := types.Eval(token.NewFileSet(), scope, token.NoPos, "interface{"+expr+"}")
		if err != nil || !types.Identical(tv.Type, y) {
			return false
		}
	}
	return true
}

// Instantiate both declarations with the same arguments to bind method receiver parameters.
func alignDeclarations(x, y genericDeclaration) (types.Type, types.Type, bool) {
	a, b := x.TypeParams(), y.TypeParams()
	if a.Len() != b.Len() {
		return nil, nil, false
	}
	if a.Len() == 0 {
		return x, y, true
	}
	if !sameConstraints(a, b) {
		return nil, nil, false
	}
	args := typeArguments(a)
	left, _ := types.Instantiate(nil, x, args, false)
	right, _ := types.Instantiate(nil, y, args, false)
	return left, right, true
}

func matchesDeclaration(want, got types.Object) bool {
	x, y := want.Type(), got.Type()
	if o, ok := want.(*types.TypeName); ok {
		if o.IsAlias() != got.(*types.TypeName).IsAlias() {
			return false
		}
		if a, ok := x.(genericDeclaration); ok {
			b, ok := y.(genericDeclaration)
			if !ok {
				return false
			}
			x, y, ok = alignDeclarations(a, b)
			if !ok {
				return false
			}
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
				if f, ok := other.(*types.Func); !ok || !matchesDeclaration(method, f) {
					return false
				}
			}
			x, y = x.Underlying(), y.Underlying()
		}
	}
	// Separate checks give local names distinct identities. Resolve the
	// declaration's local names in the implementation's package scope.
	if types.IdenticalIgnoreTags(x, y) || types.TypeString(x, nil) == types.TypeString(y, nil) {
		return true
	}
	expr := types.TypeString(x, types.RelativeTo(want.Pkg()))
	t, err := types.Eval(token.NewFileSet(), got.Pkg(), token.NoPos, expr)
	return err == nil && types.IdenticalIgnoreTags(t.Type, y)
}

// Report a stable filename without exposing host source in diagnostics.
func differingFile(a, b map[string]string) string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(names)
	for _, name := range names {
		x, left := a[name]
		y, right := b[name]
		if left != right || x != y {
			return name
		}
	}
	return ""
}
