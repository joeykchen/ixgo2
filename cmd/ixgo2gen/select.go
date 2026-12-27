package main

import (
	"fmt"
	"go/token"
	"go/types"
	"iter"
	"maps"
	"path"
	"slices"
	"strings"
)

var anyType = types.Universe.Lookup("any").Type()

// Compare native types before slot conversion. A defined bool still needs
// a conversion, while an alias of bool matches directly.
func tupleMatches(tuple *types.Tuple, want ...types.Type) bool {
	if tuple.Len() != len(want) {
		return false
	}
	for i, t := range want {
		if !types.Identical(tuple.At(i).Type(), t) {
			return false
		}
	}
	return true
}

// Automatic selection fills gaps left by sources and explicit grants.
func (o *groupEmitter) autoCandidate(name string) bool {
	return !o.excluded[name] && !o.g.isBuiltin(o.pkg, name) &&
		!o.g.seen[symbolKey(o.pkg, name)] && (o.stub == nil || o.stub.decls[name] == token.ILLEGAL)
}

// Only ordinary package functions can imply record or handle bindings.
func (o *groupEmitter) inferenceFunc(name string) *types.Func {
	if _, intrinsic := o.group.Effects[name]; intrinsic {
		return nil
	}
	fn, ok := o.pkg.Scope().Lookup(name).(*types.Func)
	if !ok || !fn.Exported() || fn.Signature().TypeParams().Len() != 0 || entryClass(fn) != "" {
		return nil
	}
	return fn
}

// Explicit aliases are emitted after their scalar and record targets.
func (o *groupEmitter) autoTypes() iter.Seq2[string, *types.TypeName] {
	return func(yield func(string, *types.TypeName) bool) {
		if !o.group.Auto {
			return
		}
		for name, obj := range exportedObjects[*types.TypeName](o.pkg) {
			if o.autoCandidate(name) && !slices.Contains(o.group.Aliases, name) && !yield(name, obj) {
				return
			}
		}
	}
}

func symbolKey(pkg *types.Package, name string) string {
	return pkg.Path() + "." + name
}

// Expand only explicit patterns. Exact names still go through the normal
// diagnostics. A typo or an unsupported signature must never silently drop
// a grant, and the order of the patterns must not affect generated code.
func expand(names []string, exports func() []string) ([]string, error) {
	if !hasWildcard(names) {
		return names, nil
	}
	available := exports()
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if !isPattern(name) {
			selected = append(selected, name)
			continue
		}
		before := len(selected)
		for _, candidate := range available {
			match, err := matchPattern(name, candidate)
			if err != nil {
				return nil, err
			}
			if match {
				selected = append(selected, candidate)
			}
		}
		if len(selected) == before {
			return nil, fmt.Errorf("pattern %q matched no exported names", name)
		}
	}
	slices.Sort(selected)
	return selected, nil
}

func matchPattern(pattern, candidate string) (bool, error) {
	match, err := path.Match(pattern, candidate)
	if err != nil {
		return false, fmt.Errorf("invalid pattern %q: %w", pattern, err)
	}
	return match, nil
}

func exportedObjects[T types.Object](pkg *types.Package) iter.Seq2[string, T] {
	return func(yield func(string, T) bool) {
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			if obj, ok := scope.Lookup(name).(T); ok && obj.Exported() && !yield(name, obj) {
				return
			}
		}
	}
}

func packageNames[T types.Object](pkg *types.Package) func() []string {
	return func() []string {
		var names []string
		for name := range exportedObjects[T](pkg) {
			names = append(names, name)
		}
		return names
	}
}

// Discovery and standalone extensions select the same static ABI. Record a
// grant only after the corresponding public declaration has been validated.
func selectSymbol(group *packageBindings, obj types.Object, literal bool) (string, error) {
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

// Only the public declaration spells the final slice as a variadic parameter.
func parameterType(sig *types.Signature, i int, name string) string {
	if sig.Variadic() && i == sig.Params().Len()-1 {
		return "..." + strings.TrimPrefix(name, "[]")
	}
	return name
}

var actionType = types.NewSignatureType(nil, nil, nil, nil, nil, false)

func actionFactory(sig *types.Signature) bool {
	return sig.TypeParams().Len() == 0 && sig.Params().Len() == 0 && tupleMatches(sig.Results(), actionType)
}

// Render the same built-in slot types as the host adapter. Using the native
// signature verbatim can refer to aliases absent from the script package.
func plainSignature(sig *types.Signature, callbacks bool) (string, error) {
	if sig.TypeParams().Len() != 0 {
		return "", fmt.Errorf("expected a non-generic package function")
	}
	if callbacks && actionFactory(sig) {
		return "() func()", nil
	}
	params := slotNames(sig.Params())
	for i, name := range params {
		if name != "" {
			continue
		}
		t := sig.Params().At(i).Type()
		cb, ok := types.Unalias(t).(*types.Signature)
		if !callbacks || !ok {
			return "", fmt.Errorf("unsupported parameter %d of type %s", i+1, t)
		}
		args, err := plainSignature(cb, false)
		if err != nil {
			return "", fmt.Errorf("callback parameter %d: %w", i+1, err)
		}
		params[i] = "func" + args
	}
	results, err := plainResults(sig.Results())
	if err != nil {
		return "", err
	}
	return signatureText(sig, params, results), nil
}

// Render after adapter selection, which needs the original slice spelling.
// The caller supplies a private parameter list.
func signatureText(sig *types.Signature, params []string, results string) string {
	if sig.Variadic() {
		last := len(params) - 1
		params[last] = parameterType(sig, last, params[last])
	}
	return "(" + strings.Join(params, ",") + ")" + results
}

func plainResults(tuple *types.Tuple) (string, error) {
	results := slotNames(tuple)
	if i := slices.Index(results, ""); i >= 0 {
		return "", fmt.Errorf("unsupported result %d of type %s", i+1, tuple.At(i).Type())
	}
	return resultList(results), nil
}

func exportedMethods(set *types.MethodSet) iter.Seq2[*types.Selection, *types.Func] {
	return func(yield func(*types.Selection, *types.Func) bool) {
		for sel := range set.Methods() {
			if fn := sel.Obj().(*types.Func); fn.Exported() && !yield(sel, fn) {
				return
			}
		}
	}
}

func hasExportedMethod(set *types.MethodSet) bool {
	for range exportedMethods(set) {
		return true
	}
	return false
}

func methodNames(set *types.MethodSet) []string {
	names := make([]string, 0, set.Len())
	for _, fn := range exportedMethods(set) {
		names = append(names, fn.Name())
	}
	return names
}

func isPattern(name string) bool { return strings.ContainsAny(name, "*?[") }

func hasWildcard(names []string) bool {
	return slices.ContainsFunc(names, isPattern)
}

func explicitNames(names []string) map[string]bool {
	if names == nil {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, name := range names {
		if !isPattern(name) {
			out[name] = true
		}
	}
	return out
}

func interfaceMethods(pkg *types.Package, name string) (*types.MethodSet, error) {
	typ, err := receiverType(pkg, name)
	if err != nil {
		return nil, err
	}
	iface, ok := typ.Type().Underlying().(*types.Interface)
	if !ok || !iface.IsMethodSet() {
		return nil, fmt.Errorf("expected a method interface, got %q", name)
	}
	return types.NewMethodSet(typ.Type()), nil
}

func validScriptFunc(expr string) bool {
	pkg, fn, hasPkg := strings.Cut(expr, ".")
	if !hasPkg {
		return validPackageName(expr) && !reservedName(expr)
	}
	return validPackageName(pkg) && validPackageName(fn) && !reservedName(fn)
}

func selectMethods(obj objectBinding, pkg *types.Package, set *types.MethodSet, auto bool) ([]string, map[string]bool, error) {
	if obj.Unwrap != "" && !validScriptFunc(obj.Unwrap) {
		return nil, nil, fmt.Errorf("invalid unwrap function %q", obj.Unwrap)
	}
	if len(obj.Mutating) != 0 && !obj.Value {
		return nil, nil, fmt.Errorf("mutating requires value")
	}
	// A class or stored handle may have only fields and XGo extension
	// functions. Explicit method patterns still require a match.
	if (auto || obj.Storage != nil) && obj.Interface == "" && len(obj.Methods) == 0 && len(obj.Symbols) == 0 {
		if len(obj.Exclude)+len(obj.ExcludeInterfaces) == 0 && !hasExportedMethod(set) {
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
	switch {
	case obj.Interface != "":
		selected, err = contractMethods(obj, pkg, set, selected)
	case len(obj.Exclude) != 0 || len(obj.ExcludeInterfaces) != 0:
		if !wildcard {
			return nil, nil, fmt.Errorf("exclude requires an interface or wildcard pattern")
		}
		selected, err = excludeMethods(obj, pkg, selected, explicit)
	case len(selected) == 0:
		return nil, nil, fmt.Errorf("expected explicit methods")
	}
	if err != nil {
		return nil, nil, err
	}
	return selected, explicit, nil
}

// A direct exclusion must match a selected, unprotected method. Excluding
// an interface silently keeps protected grants and ignores absent methods.
func excludeMethods(obj objectBinding, pkg *types.Package, selected []string, protected map[string]bool) ([]string, error) {
	names, err := expand(obj.Exclude, func() []string { return selected })
	if err != nil {
		return nil, err
	}
	excluded := make(map[string]bool, len(names))
	for _, name := range names {
		if protected[name] || !slices.Contains(selected, name) {
			if obj.Interface != "" {
				name = obj.Interface + "." + name
			}
			return nil, fmt.Errorf("invalid exclusion %s", name)
		}
		excluded[name] = true
	}
	for _, iface := range obj.ExcludeInterfaces {
		set, err := interfaceMethods(pkg, iface)
		if err != nil {
			return nil, err
		}
		for _, fn := range exportedMethods(set) {
			if !protected[fn.Name()] {
				excluded[fn.Name()] = true
			}
		}
	}
	selected = slices.DeleteFunc(selected, func(name string) bool { return excluded[name] })
	if len(selected) == 0 {
		if obj.Interface != "" {
			return nil, fmt.Errorf("no exported methods selected from %s", obj.Interface)
		}
		return nil, fmt.Errorf("no exported methods selected")
	}
	return selected, nil
}

// The host may implement excluded hooks itself. Check the remaining
// signatures against the receiver before adding its explicit extensions.
func contractMethods(obj objectBinding, pkg *types.Package, set *types.MethodSet, extra []string) ([]string, error) {
	contract, err := interfaceMethods(pkg, obj.Interface)
	if err != nil {
		return nil, err
	}
	extensions := explicitNames(extra)
	selected, err := excludeMethods(obj, pkg, methodNames(contract), extensions)
	if err != nil {
		return nil, err
	}
	for _, name := range selected {
		method := set.Lookup(nil, name)
		if method == nil || !types.Identical(method.Type(), contract.Lookup(nil, name).Type()) {
			return nil, fmt.Errorf("missing or incompatible method for %s.%s", obj.Interface, name)
		}
	}
	// A framework can promote an existing extension into its interface.
	// Check the signature above, then keep the explicit grant just once.
	selected = slices.DeleteFunc(selected, func(name string) bool { return extensions[name] })
	selected = append(selected, extra...)
	slices.Sort(selected)
	return selected, nil
}

func hasTypeParams(t types.Type) bool {
	p, ok := t.(interface{ TypeParams() *types.TypeParamList })
	return ok && p.TypeParams().Len() != 0
}

// Callers that accept aliases pass the unaliased type.
func nonGenericStruct(t types.Type) *types.Struct {
	if hasTypeParams(t) {
		return nil
	}
	st, _ := t.Underlying().(*types.Struct)
	return st
}

func receiverType(pkg *types.Package, name string) (*types.TypeName, error) {
	obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !obj.Exported() {
		return nil, fmt.Errorf("%s.%s: expected an exported defined type", pkg.Path(), name)
	}
	if hasTypeParams(obj.Type()) {
		return nil, fmt.Errorf("%s.%s: expected a non-generic receiver", pkg.Path(), name)
	}
	return obj, nil
}
