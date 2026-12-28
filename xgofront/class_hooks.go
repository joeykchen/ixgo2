package xgofront

import (
	"fmt"
	"go/types"
	"slices"

	"github.com/goplus/gogen"
)

// WithClassHooks identifies methods that the native wrappers supply to
// XGot_<base>_Main. Only that call sees narrower parameter interfaces.
// The framework's named interfaces keep their original method sets.
// Pass empty lists to restore the original entry.
func (c Config) WithClassHooks(path, base string, project, work []string) Config {
	if len(project)+len(work) == 0 {
		c.classHooks = nil
		return c
	}
	c.classHooks = &classHooks{path, base, slices.Clone(project), slices.Clone(work)}
	return c
}

type classHooks struct {
	path, base    string
	project, work []string
}

func (h *classHooks) view(pkg *types.Package) (*types.Package, error) {
	if pkg == nil {
		return nil, fmt.Errorf("XGo: missing class package %q", h.path)
	}
	entry := "XGot_" + h.base + "_Main"
	fn, ok := pkg.Scope().Lookup(entry).(*types.Func)
	if !ok || !fn.Signature().Variadic() || fn.Signature().Params().Len() != 2 ||
		fn.Signature().Results().Len() != 0 || fn.Signature().TypeParams().Len() != 0 {
		return nil, fmt.Errorf("XGo: expected %s.%s with a project and variadic work classes", h.path, entry)
	}
	params := fn.Signature().Params()
	args := []*types.Var{params.At(0), params.At(1)}
	for i, hooks := range [][]string{h.project, h.work} {
		if len(hooks) == 0 {
			continue
		}
		arg := args[i]
		t := arg.Type()
		if i == 1 {
			t = types.Unalias(t).(*types.Slice).Elem()
		}
		iface, ok := t.Underlying().(*types.Interface)
		if !ok {
			return nil, fmt.Errorf("XGo: expected an interface in %s.%s", h.path, entry)
		}
		var methods []*types.Func
		for method := range iface.Methods() {
			name := method.Name()
			if !method.Exported() || name == "Main" || name == "MainEntry" || !slices.Contains(hooks, name) {
				methods = append(methods, method)
			}
		}
		if iface.NumMethods()-len(methods) != len(hooks) {
			return nil, fmt.Errorf("XGo: invalid hooks %q for %s.%s", hooks, h.path, entry)
		}
		t = types.NewInterfaceType(methods, nil).Complete()
		if i == 1 {
			t = types.NewSlice(t)
		}
		args[i] = types.NewParam(arg.Pos(), arg.Pkg(), arg.Name(), t)
	}
	view := types.NewPackage(pkg.Path(), pkg.Name())
	base, err := h.projectBase(pkg)
	if err != nil {
		return nil, err
	}
	view.Scope().Insert(types.NewTypeName(base.Obj().Pos(), view, h.base, base))
	sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(args...), fn.Signature().Results(), true)
	view.Scope().Insert(types.NewFunc(fn.Pos(), view, entry, sig))
	insertExported(view, pkg)
	view.MarkComplete()
	return view, nil
}

// XGo attaches a synthetic Main method to the named project base. Its
// projected signature must stay local even when hosts share an importer.
// Keep the original declaration for Go type identity and all other methods.
func (h *classHooks) projectBase(pkg *types.Package) (*types.Named, error) {
	obj, ok := pkg.Scope().Lookup(h.base).(*types.TypeName)
	if !ok {
		return nil, fmt.Errorf("XGo: missing project base %s.%s", h.path, h.base)
	}
	base, ok := obj.Type().(*types.Named)
	if !ok || base.TypeParams().Len() != 0 {
		return nil, fmt.Errorf("XGo: expected a concrete project base %s.%s", h.path, h.base)
	}
	// The local name is an alias. XGo discovers overloaded methods on
	// declarations only, so initialize the unmodified package first.
	if main, _, _ := types.LookupFieldOrMethod(base, true, nil, "Main"); main == nil {
		gogen.InitXGoPackage(pkg)
	}
	methods := make([]*types.Func, 0, base.NumMethods())
	for m := range base.Methods() {
		if m.Name() == "Main" {
			if _, synthetic := gogen.CheckFuncEx(m.Signature()); synthetic {
				continue
			}
		}
		methods = append(methods, m)
	}
	return types.NewNamed(obj, base.Underlying(), methods), nil
}
