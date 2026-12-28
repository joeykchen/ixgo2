package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func (g *generator) emitSymbol(obj types.Object, group *packageBindings) error {
	if group == nil {
		group = &packageBindings{}
	}
	effects := group.Effects
	if g.isBuiltin(obj.Pkg(), obj.Name()) {
		return fmt.Errorf("already provided by ixgo2")
	}
	if _, marked := effects[obj.Name()]; marked {
		if _, fn := obj.(*types.Func); !fn {
			return fmt.Errorf("only functions can declare effects")
		}
	}
	switch t := obj.(type) {
	case *types.Const:
		return g.emitConstant(t, false)
	case *types.Var:
		// Copy the sentinel at package initialization, preserving the native
		// error's identity without sharing writable package state.
		if err := checkErrorVariable(t); err != nil {
			return err
		}
		stub, err := g.sourcePackage(t.Pkg())
		if err != nil {
			return err
		}
		get := "XgoGet" + t.Name()
		key, err := g.claimGenerated(t.Pkg(), get)
		if err != nil {
			return err
		}
		fmt.Fprintf(&g.calls, "%q: ixgo2.HostFunc[func() error](func(f ixgo2.CallFrame){ f.SetError(0, %s.%s) }),\n", key, g.importAlias(t.Pkg()), t.Name())
		fmt.Fprintf(stub, "\nvar %s = %s()", t.Name(), get)
		return nil
	case *types.TypeName:
		if t.Pkg().Name() == "main" || !dataType(t.Type()) {
			return fmt.Errorf("expected a named scalar or flat exported record")
		}
		pkg := g.importAlias(t.Pkg())
		r := g.importAlias(types.NewPackage("reflect", "reflect"))
		fmt.Fprintf(&g.calls, "%q: %s.TypeFor[%s.%s](),\n", t.Pkg().Path()+"."+t.Name(), r, pkg, t.Name())
		return nil
	}
	fn, ok := obj.(*types.Func)
	if !ok || fn.Signature().TypeParams().Len() != 0 {
		return fmt.Errorf("expected a non-generic package function")
	}
	if fn.Pkg().Name() == "main" {
		return fmt.Errorf("cannot import a command package")
	}
	var metadata string
	if effect, ok := effects[fn.Name()]; ok {
		switch effect {
		case "pure":
			metadata = "Effect: ixgo2.EffectPure, "
		case "readonly":
			metadata = "Effect: ixgo2.EffectReadOnly, "
		default:
			return fmt.Errorf("intrinsic effect %q must be pure or readonly", effect)
		}
	}
	// An interpreted wrapper keeps the public name. Give it the same
	// native entry name used for generated object wrappers.
	pkg, name := fn.Pkg(), fn.Name()
	key := pkg.Path() + "." + name
	if stub := g.stubs[pkg.Path()]; stub != nil && stub.decls[name] == token.FUNC {
		var err error
		key, err = g.claimGenerated(pkg, "Xgo"+name)
		if err != nil {
			return err
		}
	}
	opts := functionOptions{metadata: metadata, native: slices.Contains(group.NativeArgs, name)}
	return g.emitFunction(fn.Signature(), key, g.importAlias(pkg)+"."+name, opts)
}

func checkErrorVariable(v *types.Var) error {
	if !types.Identical(v.Type(), types.Universe.Lookup("error").Type()) {
		return fmt.Errorf("only error variables can be imported")
	}
	return nil
}

func literalValue(c *types.Const) (string, bool) {
	value := c.Val().ExactString()
	// Even an integral float must retain floating-point division.
	switch c.Val().Kind() {
	case constant.Int, constant.String, constant.Bool:
		return value, true
	case constant.Float:
		if v := constant.ToInt(c.Val()); v.Kind() == constant.Int {
			return v.ExactString() + ".0", true
		}
		if n, d := constant.Num(c.Val()), constant.Denom(c.Val()); n.Kind() == constant.Int && d.Kind() == constant.Int {
			return n.ExactString() + ".0/" + d.ExactString() + ".0", true
		}
		if strings.HasPrefix(strings.TrimPrefix(value, "-"), "0x") {
			return value, true
		}
		return "", false
	default:
		return "", false
	}
}

func constantDecl(c *types.Const, literal bool) (string, error) {
	value := c.Val().ExactString()
	typ := ""
	if literal {
		var ok bool
		value, ok = literalValue(c)
		if !ok {
			if c.Val().Kind() == constant.Float {
				return "", fmt.Errorf("cannot represent floating constant %s", c.Name())
			}
			return "", fmt.Errorf("unsupported literal type %s", c.Type())
		}
	} else {
		b, ok := types.Unalias(c.Type()).(*types.Basic)
		if !ok || b.Kind() == types.UntypedRune || b.Info()&(types.IsBoolean|types.IsInteger|types.IsString) == 0 {
			return "", fmt.Errorf("unsupported constant type %s", c.Type())
		}
		if b.Info()&types.IsUntyped == 0 {
			typ = " " + b.Name()
		}
	}
	return fmt.Sprintf("const %s%s = %s", c.Name(), typ, value), nil
}

func (g *generator) emitConstant(c *types.Const, literal bool) error {
	stub, err := g.sourcePackage(c.Pkg())
	if err != nil {
		return err
	}
	if literal && g.split() {
		if v := nativeLiteral(c.Val()); v != "" {
			stub.literals = append(stub.literals, fmt.Sprintf("{%q,%s}", c.Name(), v))
			return nil
		}
	}
	decl, err := constantDecl(c, literal)
	if err != nil {
		return err
	}
	fmt.Fprint(stub, "\n", decl)
	return nil
}

// A binding must reproduce the original untyped constant exactly, even on
// 32-bit targets. Wider integers and inexact fractions stay in Go source.
func nativeLiteral(v constant.Value) string {
	switch v.Kind() {
	case constant.String, constant.Bool:
		return v.ExactString()
	case constant.Int:
		if n, ok := constant.Int64Val(v); ok {
			return fmt.Sprintf("int64(%d)", n)
		}
		if n, ok := constant.Uint64Val(v); ok {
			return fmt.Sprintf("uint64(%d)", n)
		}
	case constant.Float:
		if n, ok := constant.Float64Val(v); ok {
			return fmt.Sprintf("float64(%g)", n)
		}
	}
	return ""
}

// Translate the canonical slot names into an exact Go type. Only the
// runtime decides which signatures have a register adapter.
func registerAdapter(in, out []string, variadic bool) engine.Host {
	// reflect.FuncOf rejects signatures with more than 128 total slots.
	n := len(in) + len(out)
	if n > 128 {
		return engine.Host{}
	}
	slots := make([]reflect.Type, 0, n)
	for _, names := range [][]string{in, out} {
		for _, name := range names {
			elem, slice := strings.CutPrefix(name, "[]")
			t := registerTypes[elem]
			if t == nil {
				return engine.Host{}
			}
			if slice {
				t = reflect.SliceOf(t)
			}
			slots = append(slots, t)
		}
	}
	if variadic && (len(in) == 0 || slots[len(in)-1].Kind() != reflect.Slice) {
		return engine.Host{}
	}
	t := reflect.FuncOf(slots[:len(in)], slots[len(in):], variadic)
	return engine.Adapt(reflect.Zero(t).Interface())
}

func directAdapter(in, out []string, variadic bool) bool {
	return registerAdapter(in, out, variadic).Call != nil
}

var registerTypes = map[string]reflect.Type{
	"func()":  reflect.TypeFor[func()](),
	"any":     reflect.TypeFor[any](),
	"byte":    reflect.TypeFor[byte](),
	"int":     reflect.TypeFor[int](),
	"float64": reflect.TypeFor[float64](),
	"bool":    reflect.TypeFor[bool](),
	"string":  reflect.TypeFor[string](),
	"error":   reflect.TypeFor[error](),
}

// Use the same slot names as generated method wrappers. Defined types
// that need conversion cannot be passed to an exact Go type switch.
func slotNames(tuple *types.Tuple) []string {
	names := make([]string, tuple.Len())
	for i := range names {
		names[i] = describeSlot(tuple.At(i).Type()).name
	}
	return names
}

type functionOptions struct {
	metadata string
	native   bool
}

// Imported functions and local host adapters use the same static call ABI.
func (g *generator) emitFunction(sig *types.Signature, key, target string, opts functionOptions) error {
	dst, prefix, suffix := &g.calls, fmt.Sprintf("%q: ", key), ","
	in, out := slotNames(sig.Params()), slotNames(sig.Results())
	if opts == (functionOptions{}) && actionFactory(sig) {
		out[0] = "func()"
	}
	if !opts.native {
		h := registerAdapter(in, out, sig.Variadic())
		if h.Call != nil && (opts.metadata == "" || h.Scalar.Valid()) {
			if g.contracts != nil {
				g.contracts[key] = bindingContract{script: signatureText(sig, in, resultList(out))}
			}
			if opts.metadata != "" {
				target = fmt.Sprintf("ixgo2.HostSpec{GoFunc: %s, %sDirect: true}", target, opts.metadata)
			}
			fmt.Fprintf(dst, "%s%s,\n", prefix, target)
			return nil
		}
	}
	// Only plain frame adapters can share a factory. Callbacks have no slot name.
	if opts == (functionOptions{}) && !slices.Contains(in, "") && !slices.Contains(out, "") {
		typ := signatureText(sig, in, resultList(out))
		if g.contracts != nil {
			// The same call can be emitted inline or in a shared factory.
			g.contracts[key] = bindingContract{script: typ, native: ast.NewIdent("frame")}
		}
		// Keep pairs inline for smaller Wasm hosts unless a factory already exists.
		if name, seen := g.factories[typ]; seen || g.factoryUses[typ] >= 3 {
			if !seen {
				name = fmt.Sprintf("ixgenBind%d", len(g.factories))
				g.factories[typ] = name
			}
			fmt.Fprintf(g.sharedCalls(), "%q: %s(%s),\n", key, name, target)
			if seen {
				return nil
			}
			// Inlining the factory duplicates its closure at every call site.
			dst, target, suffix = &g.wrappers, "fn", "}"
			prefix = fmt.Sprintf("\n//go:noinline\nfunc %s(fn func%s) ixgo2.HostSpec {return ", name, typ)
		}
	}
	args := make([]string, len(in))
	for i := range args {
		t := sig.Params().At(i).Type()
		if cb, ok := types.Unalias(t).(*types.Signature); ok {
			if opts.native || opts.metadata != "" {
				return fmt.Errorf("callbacks cannot be combined with native_args or intrinsic effects")
			}
			read, err := g.callbackRead(cb, i)
			if err != nil {
				return fmt.Errorf("callback parameter %d: %w", i+1, err)
			}
			args[i] = read
			continue
		}
		slot := describeSlot(t)
		if slot.name == "" {
			return fmt.Errorf("unsupported parameter %d of type %s", i+1, t)
		}
		args[i] = slot.read(i)
	}
	call := nativeCall(target, args, sig.Variadic())
	results := make([]string, len(out))
	var stores strings.Builder
	for i := range results {
		t := sig.Results().At(i).Type()
		slot := describeSlot(t)
		if slot.name == "" {
			return fmt.Errorf("unsupported result %d of type %s", i+1, t)
		}
		if !opts.native && len(results) == 1 && slot.canStoreCall() {
			call = slot.writeValue(i, call)
			results = nil
			break
		}
		results[i] = fmt.Sprintf("r%d", i)
		fmt.Fprintln(&stores, slot.writeValue(i, results[i]))
	}
	if g.callOnce[key] && opts == (functionOptions{}) {
		opts.metadata = "Effect: ixgo2.EffectCallbackOnce, "
	}
	fmt.Fprintf(dst, "%sixgo2.HostSpec{GoFunc: %s, %sInvoke: func(f ixgo2.CallFrame) {\n", prefix, target, opts.metadata)
	if opts.native {
		if opts.metadata != "" {
			return fmt.Errorf("native_args may write back arguments, cannot promise pure or readonly")
		}
		if err := g.borrowCall(target, sig.Variadic(), in, out, args, results); err != nil {
			return err
		}
	} else {
		if len(results) != 0 {
			fmt.Fprintf(dst, "%s := ", strings.Join(results, ", "))
		}
		fmt.Fprintln(dst, call)
	}
	fmt.Fprintf(dst, "%s}}%s\n", stores.String(), suffix)
	return nil
}

// Expand the final slice only at the Go call, after any argument replacement.
func nativeCall(target string, args []string, variadic bool) string {
	list := strings.Join(args, ", ")
	if variadic {
		list += "..."
	}
	return target + "(" + list + ")"
}

// A conversion failure returns zero values and the conversion error.
// WithNativeArgs handles a whole variadic tail in a single alias scope.
func (g *generator) borrowCall(target string, variadic bool, in, out, args, results []string) error {
	index := -1
	for i, typ := range in {
		if typ != "any" && typ != "[]any" {
			continue
		}
		if index >= 0 {
			return fmt.Errorf("native_args requires a single any or []any parameter")
		}
		index = i
	}
	last := len(results) - 1
	if index < 0 || last < 0 || out[last] != "error" {
		return fmt.Errorf("native_args requires one any or []any argument and a trailing error result")
	}
	param, method := in[index], "WithNative"
	if param == "[]any" {
		method = "WithNativeArgs"
	}
	args[index] = "c"
	for i := range last {
		if strings.HasPrefix(target, results[i]+".") {
			fmt.Fprintf(&g.calls, "ixgenFn := %s\n", target)
			target = "ixgenFn"
		}
		fmt.Fprintf(&g.calls, "var %s %s\n", results[i], out[i])
	}
	call := nativeCall(target, args, variadic)
	fmt.Fprintf(&g.calls, "%s := f.%s(%d,func(c %s) ", results[last], method, index, param)
	if last == 0 {
		fmt.Fprintf(&g.calls, "error { return %s })\n", call)
	} else {
		results[last] = "ixgenErr"
		fmt.Fprintf(&g.calls, "(ixgenErr error) {\n%s = %s\nreturn ixgenErr\n})\n", strings.Join(results, ", "), call)
	}
	return nil
}
