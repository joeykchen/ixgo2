package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
)

func (stub *scriptPackage) objectType(name string) {
	stub.objects = true
	if stub.hasType(name) {
		return
	}
	stub.decls[name] = token.TYPE
	stub.accessors = append(stub.accessors, name)
	fmt.Fprintf(stub, "\ntype %s struct {native any}", name)
}

// A callback can receive the original script object through a narrower
// interface. Reuse its granted methods, including any scalar conversions.
func (o *groupEmitter) declareHandle(receiver string, obj objectBinding, selected []string) error {
	name := obj.Interface
	if name == "" || len(obj.HandleMethods) == 0 {
		return fmt.Errorf("handle_methods requires an interface and at least one method")
	}
	if o.stub.decls[name] != token.ILLEGAL || name == obj.scriptType(receiver) {
		return fmt.Errorf("duplicate script type %s", name)
	}
	methods, err := expand(obj.HandleMethods, func() []string { return selected })
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, method := range methods {
		if !slices.Contains(selected, method) || seen[method] {
			return fmt.Errorf("invalid or duplicate handle method %s.%s", name, method)
		}
		seen[method] = true
	}
	if !slices.Contains(o.group.Handles, name) {
		o.group.Handles = append(slices.Clip(o.group.Handles), name)
	}
	o.stub.declareInterface(name, scriptInterface{receiver: receiver, methods: methods, handle: true})
	return nil
}

// Emit input-only handles after receivers and returned objects.
func (o *groupEmitter) emitHandles() error {
	for _, handle := range o.group.Handles {
		name := strings.TrimPrefix(handle, "*")
		if o.stub.hasType(name) {
			continue
		}
		if err := o.g.claim(o.pkg.Path() + "." + name); err != nil {
			return err
		}
		if name == handle && types.IsInterface(o.pkg.Scope().Lookup(name).Type()) {
			o.stub.decls[name] = token.TYPE
			fmt.Fprintf(o.stub, "\ntype %s interface { XgoNative() any }", name)
		} else {
			o.stub.objectType(name)
		}
	}
	return nil
}

func (o *groupEmitter) validate() error {
	for _, name := range slices.Sorted(maps.Keys(o.group.CallbackInputs)) {
		if name != o.group.classWork && !o.used["callback:"+name] {
			return fmt.Errorf("%s: unused callback input %q", o.pkg.Path(), name)
		}
	}
	for _, name := range o.group.Handles {
		if name != o.group.classWork && !o.used[name] {
			return fmt.Errorf("%s: unused handle type %q", o.pkg.Path(), name)
		}
		delete(o.used, name)
	}
	for _, entry := range o.group.Records {
		if !o.used["record:"+entry] {
			return fmt.Errorf("%s: unused record type %q", o.pkg.Path(), entry)
		}
		delete(o.used, "record:"+entry)
	}
	for _, name := range slices.Sorted(maps.Keys(o.group.Objects)) {
		for _, arg := range o.group.Objects[name].Forward {
			key := name + "." + arg
			if !o.used[key] {
				return fmt.Errorf("%s.%s: forward requires a unique named any parameter and unwrap_any", o.pkg.Path(), key)
			}
			delete(o.used, key)
		}
	}
	return nil
}

// Functions with handles, records, value objects, mapped scalars or unwrap use object call conversions.
func (o *groupEmitter) emitSymbol(obj types.Object) error {
	if class := entryClass(obj); class != "" {
		return o.g.emitEntry(obj, class)
	}

	fn, ok := obj.(*types.Func)
	if !ok || o.g.isBuiltin(o.pkg, obj.Name()) ||
		o.stub != nil && o.stub.decls[fn.Name()] == token.FUNC ||
		!o.usesAdapted(fn.Signature()) {
		return o.g.emitSymbol(obj, &o.group)
	}
	sig := fn.Signature()
	if _, marked := o.group.Effects[fn.Name()]; marked || sig.TypeParams().Len() > 0 {
		return fmt.Errorf("adapted functions must be non-generic with no intrinsic effect")
	}
	if typ, constructor := strings.CutPrefix(fn.Name(), "New"); constructor {
		if obj := o.group.Objects[typ]; obj.Payload != "" {
			fmt.Fprintf(o.stub, "\nfunc New%s(v any) %[2]s { return %[2]s{native:Xgo%[3]s(v)} }", typ, obj.scriptType(typ), obj.Payload)
			return nil
		}
	}
	return o.emitCall("", fn, sig, false)
}

func (o *groupEmitter) usesAdapted(sig *types.Signature) bool {
	if len(o.group.Handles) == 0 && len(o.records) == 0 && len(o.group.Scalars) == 0 &&
		len(o.g.scalars) == 0 && len(o.g.values) == 0 && !o.group.UnwrapAny && o.group.Unwrap == "" {
		return false
	}
	anyType := types.Universe.Lookup("any").Type()
	for i, tuple := range []*types.Tuple{sig.Params(), sig.Results()} {
		isParam := i == 0
		for v := range tuple.Variables() {
			t := v.Type()
			if o.handle(t) != "" {
				return true
			}
			if _, ok := o.recordMatch(t); ok {
				return true
			}
			if _, ok := o.recordValueResult(t); ok {
				return true
			}
			if isParam {
				if _, _, ok := o.valueObjectParam(t); ok {
					return true
				}
				if (o.group.UnwrapAny || o.group.Unwrap != "") && types.Identical(t, anyType) {
					return true
				}
				if o.group.UnwrapAny {
					if sl, ok := types.Unalias(t).(*types.Slice); ok && types.Identical(sl.Elem(), anyType) {
						return true
					}
				}
			} else if _, ok := o.valueObjectResult(t); ok {
				return true
			}
			if len(o.group.Scalars) != 0 || len(o.g.scalars) != 0 {
				if resolved, slot := o.resolve(t); slot.converts(resolved) {
					return true
				}
			}
		}
	}
	return false
}

// Parameter matching permits a pointer to a bound value. Results keep
// their declared shape and must match the bound struct directly.
func parameterBase(t types.Type) (types.Type, bool) {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		return types.Unalias(p.Elem()), true
	}
	return t, false
}

func (o *groupEmitter) valueObjectParam(t types.Type) (valueObject, bool, bool) {
	base, ptr := parameterBase(t)
	vo, ok := o.g.values[base]
	return vo, ptr, ok
}

func (o *groupEmitter) valueObjectResult(t types.Type) (valueObject, bool) {
	vo, ok := o.g.values[types.Unalias(t)]
	return vo, ok
}

func (o *groupEmitter) valueTypeRef(vo valueObject) string {
	if vo.pkg == o.pkg {
		return vo.scriptType
	}
	if o.stub != nil && o.stub.hasType(vo.scriptType) {
		if obj, ok := o.pkg.Scope().Lookup(vo.scriptType).(*types.TypeName); ok && obj.IsAlias() {
			if target, ok := o.g.values[types.Unalias(obj.Type())]; ok && target == vo {
				return vo.scriptType
			}
		}
	}
	return o.stub.importPkg(vo.pkg.Name(), vo.pkg.Path()) + "." + vo.scriptType
}

func (o *groupEmitter) emitAliases() error {
	for _, name := range o.group.Aliases {
		if err := o.emitAlias(name, false); err != nil {
			return err
		}
	}
	if o.group.Auto {
		for _, name := range o.pkg.Scope().Names() {
			if o.autoCandidate(name) {
				if err := o.emitAlias(name, true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (o *groupEmitter) emitAlias(name string, auto bool) error {
	key := o.pkg.Path() + "." + name
	obj, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !obj.Exported() || !obj.IsAlias() {
		if auto {
			return nil
		}
		return fmt.Errorf("%s: expected an exported type alias", key)
	}
	target := types.Unalias(obj.Type())
	var pkg *types.Package
	var ref string
	if vo, ok := o.g.values[target]; ok {
		pkg, ref = vo.pkg, vo.scriptType
	} else if rec, ok := o.g.records[target]; ok {
		pkg, ref = rec.pkg, rec.name
	} else if auto {
		// Automatic scalar aliases were emitted with their selected width.
		return nil
	} else if sc, ok := o.g.scalars[target]; ok {
		pkg, ref = sc.pkg, sc.name
	} else {
		return fmt.Errorf("%s: alias target %s is not bound", key, target)
	}
	stub, err := o.ensureStub()
	if err != nil {
		return err
	}
	if err := o.g.claim(key); err != nil {
		return err
	}
	if stub.hasType(name) {
		return fmt.Errorf("%s: duplicate script type %s", o.pkg.Path(), name)
	}
	if pkg != o.pkg {
		ref = stub.importPkg(pkg.Name(), pkg.Path()) + "." + ref
	}
	stub.objects = true
	stub.decls[name] = token.TYPE
	o.autoEmitted = o.autoEmitted || auto
	fmt.Fprintf(stub, "\ntype %s = %s", name, ref)
	return nil
}

func (o *groupEmitter) qualifyScriptFunc(expr string) (string, error) {
	if !validScriptFunc(expr) {
		return "", fmt.Errorf("invalid unwrap function %q", expr)
	}
	pkgAlias, fn, hasPkg := strings.Cut(expr, ".")
	if !hasPkg {
		return expr, nil
	}
	target := o.g.pkgsByName[pkgAlias]
	if target == nil {
		return "", fmt.Errorf("unknown package %q in unwrap function %q", pkgAlias, expr)
	}
	if target == o.pkg {
		return fn, nil
	}
	return o.stub.importPkg(target.Name(), target.Path()) + "." + fn, nil
}

func (o *groupEmitter) handle(t types.Type) string {
	if len(o.group.Handles) == 0 {
		return ""
	}
	name := types.TypeString(t, types.RelativeTo(o.pkg))
	if slices.Contains(o.group.Handles, name) {
		return name
	}
	return ""
}

func (o *groupEmitter) reservedMethod(receiver, method string) bool {
	return receiver != "" && (method == "XgoNative" || method == "XgoAttach" ||
		method == "XgoAddress" && o.group.Objects[receiver].Value)
}

func (o *groupEmitter) emitCall(name string, fn *types.Func, sig *types.Signature, mutating bool) error {
	method := fn.Name()
	if o.reservedMethod(name, method) {
		return fmt.Errorf("reserved object method %s", method)
	}
	g, pkg := o.g, o.pkg
	if _, err := o.ensureStub(); err != nil {
		return err
	}
	o.stub.objects = true
	obj := o.group.Objects[name]
	if obj.Payload != "" && obj.Symbols[method] == "" && payloadSetter(fn, pkg.Scope().Lookup(name).Type()) {
		o.recordMethod(name, method, "Set(v any)")
		fmt.Fprintf(o.stub, "\nfunc (p *%s) Set(v any) { if p!=nil {p.native=Xgo%s(v)} }", obj.scriptType(name), obj.Payload)
		return nil
	}
	sym := obj.symbol(name, method)
	key, err := g.claimGenerated(pkg, sym)
	if err != nil {
		return err
	}
	var params, nativeArgs, scriptArgs, slots []string
	var receiver, target, recvInit, valueResolver string
	var writeback *valueObject
	directArgs := !sig.Variadic()
	if name == "" {
		target = g.importAlias(pkg)
	} else {
		receiver = "(p *" + obj.scriptType(name) + ") "
		if obj.Value {
			// Selecting through *T also finds methods of T. Preserve T's own
			// method set for interface checks and non-addressable results.
			recv := fn.Signature().Recv().Type()
			_, ptr := types.Unalias(recv).(*types.Pointer)
			if !ptr && !mutating {
				receiver = "(p " + obj.scriptType(name) + ") "
			}
			vo, _ := o.valueObjectResult(pkg.Scope().Lookup(name).Type())
			target, slots = "recv", []string{"any"}
			if ptr && hasParameterType(sig.Params(), recv) {
				// The receiver and an argument may share storage. A separate
				// receiver writeback could overwrite changes to the argument.
				ref := g.valuePointer(vo, 0, "p", vo.scriptType)
				scriptArgs, recvInit = []string{ref.pass}, "recv := "+ref.read+"\n"
				directArgs = false
			} else {
				valueResolver = vo.resolver(g)
				scriptArgs = []string{"p.native"}
				recvInit = fmt.Sprintf("recv := %s(f.Any(0))\n", valueResolver)
				if mutating {
					writeback = &vo
				}
			}
		} else {
			scriptArgs, slots = []string{"p.XgoNative()"}, []string{"any"}
			target = obj.Resolve + "(f.Any(0))"
			if obj.Resolve == "" {
				g.handle = true
				target = fmt.Sprintf("ixgenHandle[%s](f.Any(0))", types.TypeString(sig.Recv().Type(), g.importAlias))
			}
		}
	}
	for i := range sig.Params().Len() {
		v := sig.Params().At(i)
		param := fmt.Sprintf("a%d", i)
		arg, err := o.argument(v, len(slots), param, name, method)
		if err != nil {
			return fmt.Errorf("parameter %d: %w", i+1, err)
		}
		if !arg.direct {
			directArgs = false
		}
		// Preserve the variadic tail as a slice across the private ABI.
		if sig.Variadic() && i == sig.Params().Len()-1 {
			arg.decl = "..." + strings.TrimPrefix(arg.decl, "[]")
			arg.read += "..."
		}
		params = append(params, param+" "+arg.decl)
		scriptArgs = append(scriptArgs, arg.pass)
		slots = append(slots, arg.slot)
		nativeArgs = append(nativeArgs, arg.read)
	}
	call := target + "." + method + "(" + strings.Join(nativeArgs, ",") + ")"
	pass := sym + "(" + strings.Join(scriptArgs, ",") + ")"
	result, err := o.results(sig.Results(), pass, call, writeback)
	if err != nil {
		return err
	}
	// Native functions already match a direct scalar ABI. Value methods
	// use an adapter, which can also return a packed local payload.
	direct := directArgs && result.direct && directAdapter(slots, result.slots)
	if direct && obj.Value && !mutating && result.packed.packer != "" {
		result.pass = "return " + result.packed.scriptType + "{native:" + pass + "}"
	}
	decl := method + "(" + strings.Join(params, ",") + ")" + result.decl
	o.recordMethod(name, method, decl)
	fmt.Fprintf(o.stub, "\nfunc %s%s { %s }", receiver, decl, result.pass)
	switch {
	case direct && obj.Value:
		emitDirectValueCall(&g.calls, key, valueResolver, method, slots, resultList(result.slots), mutating, result.packed)
	case direct && name == "" && result.packed.packer == "":
		fmt.Fprintf(&g.calls, "%q: %s.%s,\n", key, target, method)
	default:
		fmt.Fprintf(&g.calls, "%q:ixgo2.HostFunc[func(%s)%s](func(f ixgo2.CallFrame){%s%s}),\n", key, strings.Join(slots, ","), resultList(result.slots), recvInit, result.call)
	}
	return nil
}

func (o *groupEmitter) recordMethod(name, method, decl string) {
	if name == "" {
		return
	}
	if o.stub.methods == nil {
		o.stub.methods = make(map[string]string)
	}
	o.stub.methods[name+"."+method] = decl
}

func emitDirectValueCall(calls *strings.Builder, key, resolver, method string, slots []string, ret string, mutating bool, result valueObject) {
	params := make([]string, len(slots))
	args := make([]string, len(slots))
	for i, s := range slots {
		arg := fmt.Sprintf("a%d", i)
		if arg == resolver || strings.HasPrefix(resolver, arg+".") {
			arg = fmt.Sprintf("ixgenArg%d", i)
		}
		args[i], params[i] = arg, arg+" "+s
	}
	body := fmt.Sprintf("recv.%s(%s)", method, strings.Join(args[1:], ","))
	if mutating {
		body += ";return " + result.pack("recv")
	} else if ret != "" {
		body = "return " + result.pack(body)
	}
	fmt.Fprintf(calls, "%q:func(%s)%s{recv:=%s(%s);%s},\n",
		key, strings.Join(params, ","), ret, resolver, args[0], body)
}

func (o *groupEmitter) supportsFunction(fn *types.Func) bool {
	if fn.Pkg().Name() == "main" {
		return false
	}
	if entryClass(fn) != "" {
		return o.stub == nil || o.stub.decls[fn.Name()] != token.FUNC
	}
	sig := fn.Signature()
	if sig.TypeParams().Len() != 0 {
		return false
	}
	if o.usesAdapted(sig) {
		if _, marked := o.group.Effects[fn.Name()]; marked {
			return false
		}
		return o.supportsSignature("", fn.Name(), sig)
	}
	_, err := plainSignature(sig, true)
	return err == nil
}

func (o *groupEmitter) supportsSignature(receiver, method string, sig *types.Signature) bool {
	if o.reservedMethod(receiver, method) {
		return false
	}
	for i := range sig.Params().Len() {
		if !o.supportsParam(sig.Params().At(i).Type()) {
			return false
		}
	}
	for i := range sig.Results().Len() {
		if !o.supportsResult(sig.Results().At(i).Type()) {
			return false
		}
	}
	return true
}

func (o *groupEmitter) supportsParam(raw types.Type) bool {
	t, slot := o.resolve(raw)
	if cb, ok := t.Underlying().(*types.Signature); ok {
		for i := range cb.Params().Len() {
			pt := cb.Params().At(i).Type()
			pslot := o.callbackSlot(pt)
			if pslot.name != "" {
				continue
			}
			local := types.TypeString(pt, types.RelativeTo(o.pkg))
			if o.group.CallbackInputs[local] == "" {
				return false
			}
			obj, named := o.pkg.Scope().Lookup(local).(*types.TypeName)
			_, iface := pt.Underlying().(*types.Interface)
			if !named || !obj.Exported() || !iface || o.stub == nil || !o.stub.hasType(local) {
				return false
			}
		}
		for i := range cb.Results().Len() {
			if o.callbackSlot(cb.Results().At(i).Type()).name == "" {
				return false
			}
		}
		return true
	}
	if list, ok := types.Unalias(t).(*types.Slice); ok {
		elem := o.callbackSlot(list.Elem())
		return elem.slice().name != ""
	}
	if slot.box == "Any" {
		return true
	}
	if _, ok := o.recordMatch(t); ok {
		return true
	}
	if _, _, ok := o.valueObjectParam(t); ok {
		return true
	}
	if local := o.handle(t); local != "" {
		n := strings.TrimPrefix(local, "*")
		obj, ok := o.pkg.Scope().Lookup(n).(*types.TypeName)
		if !ok || !obj.Exported() {
			return false
		}
		if iface, ok := obj.Type().Underlying().(*types.Interface); ok && !iface.IsMethodSet() {
			return false
		}
		return true
	}
	if slot.name == "" {
		return false
	}
	if slot.converts(t) {
		if _, name := o.nativeScalar(t); name != "" {
			return true
		}
		if slot.name == "int" {
			for _, name := range o.group.Literals {
				if c, ok := o.pkg.Scope().Lookup(name).(*types.Const); ok && c.Exported() && types.Identical(c.Type(), t) {
					return true
				}
			}
		}
		return false
	}
	return true
}

func (o *groupEmitter) supportsResult(t types.Type) bool {
	if _, ok := o.recordValueResult(t); ok {
		return true
	}
	if _, ok := o.valueObjectResult(t); ok {
		return true
	}
	if handle := o.handle(t); handle != "" {
		name := strings.TrimPrefix(handle, "*")
		n, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || !n.Exported() || n.IsAlias() {
			return false
		}
		if iface, ok := t.Underlying().(*types.Interface); ok && iface.IsMethodSet() {
			if o.stub == nil {
				return false
			}
			for typ, methods := range o.stub.direct {
				named, ok := o.pkg.Scope().Lookup(typ).(*types.TypeName)
				if !ok || !types.Implements(types.NewPointer(named.Type()), iface) {
					continue
				}
				allPresent := true
				for m := range iface.Methods() {
					if m.Exported() && !slices.Contains(methods, m.Name()) {
						allPresent = false
						break
					}
				}
				if allPresent {
					return true
				}
			}
			return false
		}
		_, isStruct := n.Type().Underlying().(*types.Struct)
		_, isPtr := t.(*types.Pointer)
		return isPtr && isStruct && o.stub != nil && o.stub.direct[name] != nil
	}
	_, slot := o.resolve(t)
	return slot.name != ""
}

type methodArgument struct {
	decl, slot, pass, read string
	direct                 bool
}

func (o *groupEmitter) argument(v *types.Var, index int, param, receiver, method string) (methodArgument, error) {
	g, pkg := o.g, o.pkg
	t, slot := o.resolve(v.Type())
	if sig, ok := t.Underlying().(*types.Signature); ok {
		return o.callbackArgument(sig, index, param)
	}
	if list, ok := types.Unalias(t).(*types.Slice); ok {
		arg, err := o.sliceArgument(list, index, param)
		if err != nil {
			return methodArgument{}, err
		}
		if o.group.UnwrapAny && types.Identical(list.Elem(), types.Universe.Lookup("any").Type()) {
			obj := o.group.Objects[receiver]
			fwd := method + "." + v.Name()
			if v.Name() != "" && v.Name() != "_" && slices.Contains(obj.Forward, fwd) {
				o.used[receiver+"."+fwd] = true
			} else {
				o.enableUnwrapSlice()
				arg.pass = "ixgenArguments(" + param + ")"
			}
		}
		return arg, nil
	}
	if slot.box == "Any" {
		pass := param
		obj := o.group.Objects[receiver]
		unwrapExpr := obj.Unwrap
		if receiver == "" && unwrapExpr == "" {
			unwrapExpr = o.group.Unwrap
		}
		if unwrapExpr != "" {
			fn, err := o.qualifyScriptFunc(unwrapExpr)
			if err != nil {
				return methodArgument{}, err
			}
			pass = fn + "(" + param + ")"
		} else if o.group.UnwrapAny {
			arg := method + "." + v.Name()
			if v.Name() != "" && v.Name() != "_" && slices.Contains(obj.Forward, arg) {
				o.used[receiver+"."+arg] = true
			} else {
				o.enableUnwrap()
				pass = "ixgenArgument(" + param + ")"
			}
		}
		return methodArgument{slot.name, slot.name, pass, slot.read(index), true}, nil
	}
	if rec, ok := o.recordMatch(t); ok {
		o.used["record:"+rec.entry] = true
		g.handle = true
		return methodArgument{rec.entry, "any", param + ".XgoNative()", fmt.Sprintf("ixgenHandle[%s](f.Any(%d))", rec.goExpr(g.importAlias(pkg)), index), false}, nil
	}
	if vo, isPtr, ok := o.valueObjectParam(t); ok {
		decl := o.valueTypeRef(vo)
		if isPtr {
			return g.valuePointer(vo, index, param, decl), nil
		}
		goType := g.importAlias(vo.pkg) + "." + vo.name
		g.handle = true
		return methodArgument{decl, "any", param + ".XgoNative()", fmt.Sprintf("ixgenHandle[%s](f.Any(%d))", goType, index), false}, nil
	}
	if local := o.handle(t); local != "" {
		n := strings.TrimPrefix(local, "*")
		obj, ok := pkg.Scope().Lookup(n).(*types.TypeName)
		if !ok || !obj.Exported() {
			return methodArgument{}, fmt.Errorf("expected an exported local handle type, got %s", local)
		}
		if iface, ok := obj.Type().Underlying().(*types.Interface); ok && !iface.IsMethodSet() {
			return methodArgument{}, fmt.Errorf("constraint interface cannot be used as a handle")
		}
		o.used[local] = true
		g.handle = true
		pass := param + ".XgoNative()"
		if types.IsInterface(t) {
			o.enableUnwrap()
			pass = "ixgenArgument(" + param + ")"
		}
		return methodArgument{local, "any", pass, fmt.Sprintf("ixgenHandle[%s](f.Any(%d))", types.TypeString(t, g.importAlias), index), false}, nil
	}
	if slot.name == "" {
		return methodArgument{}, fmt.Errorf("unsupported type %s", t)
	}
	typ, read := slot.name, slot.read(index)
	direct := slot.basic != nil && !slot.converts(t)
	if slot.converts(t) {
		if native := o.scalarConversion(t); native != "" {
			read = native + "(" + read + ")"
		} else {
			// An unexported integer type cannot be named outside its package.
			// Infer it from the explicitly granted constants of that exact type.
			var choices []string
			if typ == "int" {
				for _, name := range o.group.Literals {
					c, ok := pkg.Scope().Lookup(name).(*types.Const)
					if ok && c.Exported() && types.Identical(c.Type(), t) {
						choices = append(choices, g.importAlias(pkg)+"."+name)
					}
				}
			}
			if len(choices) == 0 {
				return methodArgument{}, fmt.Errorf("cannot construct %s from selected constants", t)
			}
			g.enum = true
			read = "ixgenEnum(" + read + "," + strings.Join(choices, ",") + ")"
		}
	}
	return methodArgument{typ, typ, param, read, direct}, nil
}

// A script package can expose a different integer width for a Go enum.
// Type-check this declaration independently of its use in any method.
func (o *groupEmitter) emitScalars() error {
	for _, name := range slices.Sorted(maps.Keys(o.group.Scalars)) {
		key := o.pkg.Path() + "." + name
		obj, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || !obj.Exported() || o.g.isBuiltin(o.pkg, name) {
			return fmt.Errorf("%s: expected an exported scalar type", key)
		}
		width := o.group.Scalars[name]
		source, _ := obj.Type().Underlying().(*types.Basic)
		target, _ := types.Universe.Lookup(width).(*types.TypeName)
		if source == nil || target == nil {
			return fmt.Errorf("%s: invalid scalar mapping to %q", key, width)
		}
		basic, ok := types.Unalias(target.Type()).(*types.Basic)
		const classes = types.IsBoolean | types.IsInteger | types.IsFloat | types.IsComplex | types.IsString
		if !ok || scalarName(basic) == "" || source.Info()&classes != basic.Info()&classes {
			return fmt.Errorf("%s: invalid scalar mapping to %q", key, width)
		}
		if err := o.emitScalar(obj, width, basic); err != nil {
			return err
		}
	}
	return nil
}

func (o *groupEmitter) emitAutoScalars() error {
	if !o.group.Auto {
		return nil
	}
	var scalars map[string]string
	for _, name := range o.pkg.Scope().Names() {
		if !o.autoCandidate(name) || slices.Contains(o.group.Aliases, name) {
			continue
		}
		obj, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || !obj.Exported() {
			continue
		}
		base := types.Unalias(obj.Type())
		if named, ok := base.(*types.Named); ok && named.TypeParams().Len() != 0 {
			continue
		}
		basic, ok := base.Underlying().(*types.Basic)
		if !ok || scalarName(basic) == "" {
			continue
		}
		if mapped, ok := o.g.scalars[base]; ok {
			basic = mapped.basic
		}
		if err := o.emitScalar(obj, basic.Name(), basic); err != nil {
			return err
		}
		if scalars == nil {
			scalars = maps.Clone(o.group.Scalars)
			if scalars == nil {
				scalars = make(map[string]string)
			}
		}
		scalars[name] = basic.Name()
	}
	if scalars != nil {
		o.group.Scalars = scalars
	}
	return nil
}

func (o *groupEmitter) emitScalar(obj *types.TypeName, width string, basic *types.Basic) error {
	g, pkg, name := o.g, o.pkg, obj.Name()
	if err := g.claim(pkg.Path() + "." + name); err != nil {
		return err
	}
	stub, err := o.ensureStub()
	if err != nil {
		return err
	}
	if stub.decls[name] != token.ILLEGAL {
		return fmt.Errorf("%s: duplicate script type %s", pkg.Path(), name)
	}
	if named, ok := types.Unalias(obj.Type()).(*types.Named); ok {
		if g.scalars == nil {
			g.scalars = make(map[types.Type]scalarMapping)
		}
		// Preserve the first public spelling selected for an automatic alias.
		if _, exists := g.scalars[named]; !exists || o.group.Scalars[name] != "" {
			g.scalars[named] = scalarMapping{pkg: pkg, name: name, basic: basic}
		}
	}
	stub.decls[name] = token.TYPE
	fmt.Fprintf(stub, "\ntype %s = %s", name, width)
	return nil
}

func (o *groupEmitter) enableUnwrap() {
	if !o.stub.unwrap {
		o.stub.unwrap = true
		o.stub.WriteString(unwrapValue)
	}
}

func (o *groupEmitter) enableUnwrapSlice() {
	if !o.stub.unwrapSlice {
		o.stub.unwrapSlice = true
		o.stub.WriteString(unwrapSliceValue)
	}
}

const unwrapValue = `
func ixgenArgument(v any) any {
    if obj,ok:=v.(interface{XgoNative() any});ok{return obj.XgoNative()}
    return v
}
`

const unwrapSliceValue = `
func ixgenArguments(items []any) []any {
    var out []any
    for i, item := range items {
        if obj, ok := item.(interface{XgoNative() any}); ok {
            if out == nil {
                out = make([]any, len(items))
                copy(out, items)
            }
            out[i] = obj.XgoNative()
        }
    }
    if out == nil {
        return items
    }
    return out
}
`

const handleValue = `
func ixgenHandle[T any](v any) T {
    if v==nil { var zero T; return zero }
    return v.(T)
}
`

const enumValue = `
func ixgenEnum[T ~int](n int, allowed ...T) T {
    for _,v:=range allowed {if int(v)==n {return v}}
    panic("invalid enum argument")
}
`
