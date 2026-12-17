package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

type extensionCallback struct {
	name, recv, helper string
	handler            *types.Signature
	result             string
	alias              bool
}

// XGo represents generic methods as package functions. A selected receiver
// grants its methods, including a callback registration that just forwards
// the zero value of T and the handler to an exported native helper.
func extensionCallbacks(pkg *types.Package, exports exportFiles, names []string, declared map[string]bool) []extensionCallback {
	scope := pkg.Scope()
	var callbacks []extensionCallback
	var decls valueDecls
	for _, name := range scope.Names() {
		suffix, ok := strings.CutPrefix(name, "XGot_")
		if !ok || declared[name] {
			continue
		}
		recv, method, ok := strings.Cut(suffix, "_XGox_")
		if !ok || !token.IsExported(method) || declared[recv] || !slices.Contains(names, recv) {
			continue
		}
		fn, ok := scope.Lookup(name).(*types.Func)
		obj, _ := scope.Lookup(recv).(*types.TypeName)
		if !ok || fn.Signature().TypeParams().Len() != 1 || obj == nil || obj.IsAlias() || !obj.Exported() {
			continue
		}
		if _, ok := obj.Type().Underlying().(*types.Struct); !ok {
			continue
		}
		if decls == nil {
			decls = exports.valueDecls(pkg.Path())
		}
		helper, cb := callbackForwarder(fn, obj, decls[name].FuncDecl)
		if helper == "" || declared[helper] {
			continue
		}
		result, err := plainResults(cb.Results())
		if err != nil {
			continue
		}
		alias := name + "__0"
		callbacks = append(callbacks, extensionCallback{
			name: name, recv: recv, helper: helper, handler: cb, result: result,
			alias: !strings.Contains(name, "__") && !declared[alias] && scope.Lookup(alias) == nil,
		})
	}
	return callbacks
}

// Require the complete body to be "var v T; helper(receiver, v, handler)".
// A matching signature alone cannot justify bypassing the original body.
func callbackForwarder(fn *types.Func, recv *types.TypeName, decl *ast.FuncDecl) (string, *types.Signature) {
	sig := fn.Signature()
	anyType := types.Universe.Lookup("any").Type()
	if decl == nil || len(decl.Body.List) != 2 || sig.Params().Len() != 2 || sig.Results().Len() != 0 ||
		!types.Identical(sig.Params().At(0).Type(), types.NewPointer(recv.Type())) {
		return "", nil
	}
	t := sig.TypeParams().At(0)
	cb, ok := types.Unalias(sig.Params().At(1).Type()).(*types.Signature)
	if !ok || !types.Identical(t.Constraint(), anyType) || cb.Params().Len() != 1 ||
		!types.Identical(cb.Params().At(0).Type(), t) {
		return "", nil
	}
	first, ok := decl.Body.List[0].(*ast.DeclStmt)
	last, callStmt := decl.Body.List[1].(*ast.ExprStmt)
	if !ok || !callStmt {
		return "", nil
	}
	vars, ok := first.Decl.(*ast.GenDecl)
	call, invokes := last.X.(*ast.CallExpr)
	if !ok || vars.Tok != token.VAR || len(vars.Specs) != 1 || !invokes || len(call.Args) != 3 {
		return "", nil
	}
	v := vars.Specs[0].(*ast.ValueSpec)
	target, ok := call.Fun.(*ast.Ident)
	if !ok || !target.IsExported() || len(v.Names) != 1 || len(v.Values) != 0 || !isIdent(v.Type, t.Obj().Name()) ||
		!isIdent(call.Args[0], sig.Params().At(0).Name()) || !isIdent(call.Args[1], v.Names[0].Name) ||
		!isIdent(call.Args[2], sig.Params().At(1).Name()) {
		return "", nil
	}
	helper, ok := fn.Pkg().Scope().Lookup(target.Name).(*types.Func)
	if !ok {
		return "", nil
	}
	h := helper.Signature()
	if h.TypeParams().Len() != 0 || h.Params().Len() != 3 || h.Results().Len() != 0 ||
		!types.Identical(h.Params().At(0).Type(), sig.Params().At(0).Type()) ||
		!types.Identical(h.Params().At(1).Type(), anyType) || !types.Identical(h.Params().At(2).Type(), anyType) {
		return "", nil
	}
	// The VM callback carries a boxed value. Its result types stay unchanged.
	arg := types.NewParam(token.NoPos, nil, "", anyType)
	erased := types.NewSignatureType(nil, nil, nil, types.NewTuple(arg), cb.Results(), false)
	return target.Name, erased
}

func (e *groupEmitter) emitExtensionCallback(cb extensionCallback) error {
	g, api, name, recv, result := e.g, e.api, cb.name, cb.recv, cb.result
	bridge := "Xgo" + strings.TrimPrefix(name, "XGot_")
	key, err := g.claimGenerated(e.pkg, bridge)
	if err != nil {
		return err
	}
	wrapper, err := g.callbackWrapper(cb.handler)
	if err != nil {
		return err
	}
	ret := ""
	if result != "" {
		ret = "return "
	}
	param := "T"
	if recv == param {
		param = "E"
	}
	sig := fmt.Sprintf("[%s any](p *%s, handle func(%s)%s)", param, recv, param, result)
	fmt.Fprintf(api, "func %s%s {}\n", name, sig)
	fmt.Fprintf(e.stub, `
func %s%s {
	var v %s
	var callback func(any)%s
	if handle != nil {
		callback = func(x any)%s { %shandle(x.(%s)) }
	}
	%s(p.XgoNative(), v, callback)
}
`, name, sig, param, result, result, ret, param, bridge)
	// Older XGo callers may use the first overload explicitly.
	if cb.alias {
		alias := name + "__0"
		fmt.Fprintf(api, "func %s%s {}\n", alias, sig)
		fmt.Fprintf(e.stub, "func %s%s {%s(p,handle)}\n", alias, sig, name)
	}
	pkg := g.importAlias(e.pkg)
	// The helper takes any. Boxing a typed nil function would make it non-nil.
	fmt.Fprintf(&g.calls, `%q: ixgo2.HostFunc[func(any,any,func(any)%s)](func(f ixgo2.CallFrame){
		ixgenSample, ixgenBox := ixgenStructSample(f.Any(1))
		var ixgenHandler any
		if ixgenCall := %s(f.Callback(2)); ixgenCall != nil {
			ixgenHandler = func(v any)%s { %sixgenCall(ixgenBox(v)) }
		}
		%s.%s(f.Any(0).(*%s.%s), ixgenSample, ixgenHandler)
	}),
`, key, result, wrapper, result, ret, pkg, cb.helper, pkg, recv)
	return nil
}

// All registrations in a package share the same projection. Leave validation
// of the sample to the native helper, including its error for non-structs.
const structSampleHelper = `
func ixgenStructSample(sample any) (any,func(any)any) {
	typ,box,err:=ixgo2.NativeStruct(sample,reflectx.NamedTypeOf)
	if err!=nil { panic(err) }
	if typ!=nil { return reflect.Zero(typ).Interface(), box }
	// Give native kind checks a non-struct type even for a nil interface.
	if sample==nil { sample=(*any)(nil) }
	return sample,func(v any)any{return v}
}
`
