package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"path"
	"slices"
	"strings"
)

// Automatic selection fills gaps left by sources and explicit grants.
func (o *groupEmitter) autoCandidate(name string) bool {
	return !o.excluded[name] && !o.g.isBuiltin(o.pkg, name) &&
		!o.g.seen[o.pkg.Path()+"."+name] && (o.stub == nil || o.stub.decls[name] == token.ILLEGAL)
}

// Expand only explicit patterns. Exact names still go through the normal
// diagnostics. A typo or an unsupported signature must never silently drop
// a grant, and the order of the patterns must not affect generated code.
func expand(names []string, exports func() []string) ([]string, error) {
	var available, selected []string
	for i, name := range names {
		if !strings.ContainsAny(name, "*?[") {
			if selected != nil {
				selected = append(selected, name)
			}
			continue
		}
		if selected == nil {
			available = exports()
			selected = append(make([]string, 0, len(names)), names[:i]...)
		}
		before := len(selected)
		for _, candidate := range available {
			match, err := path.Match(name, candidate)
			if err != nil {
				return nil, fmt.Errorf("invalid pattern %q: %w", name, err)
			}
			if match {
				selected = append(selected, candidate)
			}
		}
		if len(selected) == before {
			return nil, fmt.Errorf("pattern %q matched no exported names", name)
		}
	}
	if selected == nil {
		return names, nil
	}
	slices.Sort(selected)
	return selected, nil
}

func packageNames[T types.Object](pkg *types.Package) func() []string {
	return func() []string {
		var names []string
		for _, name := range pkg.Scope().Names() {
			if obj, ok := pkg.Scope().Lookup(name).(T); ok && obj.Exported() {
				names = append(names, name)
			}
		}
		return names
	}
}

// Discovery and standalone extensions select the same static ABI. Record a
// grant only after the corresponding public declaration has been validated.
func (group *packageBindings) selectSymbol(obj types.Object, literal bool) (string, error) {
	name := obj.Name()
	var decl string
	switch o := obj.(type) {
	case *types.Func:
		if o.Pkg().Name() == "main" {
			return "", fmt.Errorf("cannot import a command package")
		}
		sig, err := plainSignature(o.Signature(), true)
		if err != nil {
			return "", err
		}
		decl = "func " + name + sig
	case *types.Const:
		var err error
		decl, err = constantDecl(o, literal)
		if err != nil {
			return "", err
		}
	case *types.Var:
		if err := checkErrorVariable(o); err != nil {
			return "", err
		}
		decl = "var " + name + " error"
	default:
		return "", fmt.Errorf("unsupported package symbol %s", name)
	}
	if literal {
		group.Literals = append(group.Literals, name)
	} else {
		group.Names = append(group.Names, name)
	}
	return decl, nil
}

// Render the same built-in slot types as the host adapter. Using the native
// signature verbatim can refer to aliases absent from the script package.
func plainSignature(sig *types.Signature, callbacks bool) (string, error) {
	if sig.TypeParams().Len() != 0 {
		return "", fmt.Errorf("expected a non-generic package function")
	}
	params := make([]string, sig.Params().Len())
	for i := range params {
		t := sig.Params().At(i).Type()
		if cb, ok := types.Unalias(t).(*types.Signature); callbacks && ok {
			args, err := plainSignature(cb, false)
			if err != nil {
				return "", fmt.Errorf("callback parameter %d: %w", i+1, err)
			}
			params[i] = "func" + args
		} else {
			params[i] = describeSlot(t).name
		}
		if params[i] == "" {
			return "", fmt.Errorf("unsupported parameter %d of type %s", i+1, t)
		}
		if sig.Variadic() && i == len(params)-1 {
			params[i] = "..." + strings.TrimPrefix(params[i], "[]")
		}
	}
	results, err := plainResults(sig.Results())
	if err != nil {
		return "", err
	}
	return "(" + strings.Join(params, ",") + ")" + results, nil
}

func plainResults(tuple *types.Tuple) (string, error) {
	results := make([]string, tuple.Len())
	for i := range results {
		results[i] = describeSlot(tuple.At(i).Type()).name
		if results[i] == "" {
			return "", fmt.Errorf("unsupported result %d of type %s", i+1, tuple.At(i).Type())
		}
	}
	return resultList(results), nil
}

func methodNames(set *types.MethodSet) []string {
	var names []string
	for method := range set.Methods() {
		if m := method.Obj(); m.Exported() {
			names = append(names, m.Name())
		}
	}
	return names
}

func hasWildcard(names []string) bool {
	for _, name := range names {
		if strings.ContainsAny(name, "*?[") {
			return true
		}
	}
	return false
}

func explicitNames(names []string) map[string]bool {
	var out map[string]bool
	for _, name := range names {
		if !strings.ContainsAny(name, "*?[") {
			if out == nil {
				out = make(map[string]bool)
			}
			out[name] = true
		}
	}
	return out
}

func excludedInterfaceMethods(pkg *types.Package, ifaces []string) ([]string, error) {
	var excluded []string
	for _, name := range ifaces {
		typ, err := receiverType(pkg, name)
		if err != nil {
			return nil, err
		}
		iface, ok := typ.Type().Underlying().(*types.Interface)
		if !ok || !iface.IsMethodSet() {
			return nil, fmt.Errorf("expected a method interface, got %q", name)
		}
		excluded = append(excluded, methodNames(types.NewMethodSet(typ.Type()))...)
	}
	return excluded, nil
}

func validScriptFunc(expr string) bool {
	pkg, fn, hasPkg := strings.Cut(expr, ".")
	if !hasPkg {
		return validPackageName(expr) && !reservedName(expr)
	}
	return validPackageName(pkg) && validPackageName(fn) && !reservedName(fn)
}

func (obj objectBinding) selectMethods(pkg *types.Package, set *types.MethodSet, auto bool) ([]string, map[string]bool, error) {
	if obj.Unwrap != "" && !validScriptFunc(obj.Unwrap) {
		return nil, nil, fmt.Errorf("invalid unwrap function %q", obj.Unwrap)
	}
	if len(obj.Mutating) != 0 && !obj.Value {
		return nil, nil, fmt.Errorf("mutating requires value")
	}
	// A class or stored handle may have only fields and XGo extension
	// functions. Explicit method patterns still require a match.
	if (auto || obj.Storage != nil) && obj.Interface == "" && len(obj.Methods) == 0 && len(obj.Symbols) == 0 {
		if len(obj.Exclude)+len(obj.ExcludeInterfaces) == 0 && len(methodNames(set)) == 0 {
			return nil, nil, nil
		}
		if auto {
			obj.Methods = []string{"*"}
		}
	}
	names := obj.Methods
	if obj.Interface == "" && names == nil {
		names = slices.Sorted(maps.Keys(obj.Symbols))
	}
	explicit := explicitNames(names)
	wildcard := hasWildcard(names)
	if obj.SkipUnsupported && obj.Interface == "" && !wildcard {
		return nil, nil, fmt.Errorf("skip_unsupported requires an interface or wildcard pattern")
	}
	selected, err := expand(names, func() []string { return methodNames(set) })
	if err != nil {
		return nil, nil, err
	}
	if obj.Interface != "" {
		selected, err = obj.contractMethods(pkg, set, selected)
		if err != nil {
			return nil, nil, err
		}
		return selected, explicit, nil
	}
	if len(obj.Exclude) != 0 || len(obj.ExcludeInterfaces) != 0 {
		if !wildcard {
			return nil, nil, fmt.Errorf("exclude requires an interface or wildcard pattern")
		}
		excluded, err := expand(obj.Exclude, func() []string { return selected })
		if err != nil {
			return nil, nil, err
		}
		for _, name := range excluded {
			if !slices.Contains(selected, name) || explicit[name] {
				return nil, nil, fmt.Errorf("invalid exclusion %s", name)
			}
		}
		ifaceExcluded, err := excludedInterfaceMethods(pkg, obj.ExcludeInterfaces)
		if err != nil {
			return nil, nil, err
		}
		for _, name := range ifaceExcluded {
			if !explicit[name] {
				excluded = append(excluded, name)
			}
		}
		selected = slices.DeleteFunc(selected, func(name string) bool { return slices.Contains(excluded, name) })
		if len(selected) == 0 {
			return nil, nil, fmt.Errorf("no exported methods selected")
		}
	}
	if len(selected) == 0 {
		return nil, nil, fmt.Errorf("expected explicit methods")
	}
	return selected, explicit, nil
}

// The host may implement excluded hooks itself. Check the remaining
// signatures against the receiver before adding its explicit extensions.
func (obj objectBinding) contractMethods(pkg *types.Package, set *types.MethodSet, extra []string) ([]string, error) {
	typ, err := receiverType(pkg, obj.Interface)
	if err != nil {
		return nil, err
	}
	iface, ok := typ.Type().Underlying().(*types.Interface)
	if !ok || !iface.IsMethodSet() {
		return nil, fmt.Errorf("expected a method interface, got %q", obj.Interface)
	}
	contract := types.NewMethodSet(typ.Type())
	all := methodNames(contract)
	excluded, err := expand(obj.Exclude, func() []string { return all })
	if err != nil {
		return nil, err
	}
	for _, name := range excluded {
		if !slices.Contains(all, name) || slices.Contains(extra, name) {
			return nil, fmt.Errorf("invalid exclusion %s.%s", obj.Interface, name)
		}
	}
	ifaceExcluded, err := excludedInterfaceMethods(pkg, obj.ExcludeInterfaces)
	if err != nil {
		return nil, err
	}
	for _, name := range ifaceExcluded {
		if !slices.Contains(extra, name) {
			excluded = append(excluded, name)
		}
	}
	selected := slices.DeleteFunc(all, func(name string) bool { return slices.Contains(excluded, name) })
	if len(selected) == 0 {
		return nil, fmt.Errorf("no exported methods selected from %s", obj.Interface)
	}
	for _, name := range selected {
		method := set.Lookup(nil, name)
		if method == nil || !types.Identical(method.Type(), contract.Lookup(nil, name).Type()) {
			return nil, fmt.Errorf("missing or incompatible method for %s.%s", obj.Interface, name)
		}
	}
	// A framework can promote an existing extension into its interface.
	// Check the signature above, then keep the explicit grant just once.
	selected = slices.DeleteFunc(selected, func(name string) bool { return slices.Contains(extra, name) })
	selected = append(selected, extra...)
	slices.Sort(selected)
	return selected, nil
}

func receiverType(pkg *types.Package, name string) (*types.TypeName, error) {
	obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !obj.Exported() {
		return nil, fmt.Errorf("%s.%s: expected an exported defined type", pkg.Path(), name)
	}
	if t, ok := obj.Type().(interface{ TypeParams() *types.TypeParamList }); ok && t.TypeParams().Len() != 0 {
		return nil, fmt.Errorf("%s.%s: expected a non-generic receiver", pkg.Path(), name)
	}
	return obj, nil
}
