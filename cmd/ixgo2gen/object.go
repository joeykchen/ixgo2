package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func (stub *scriptPackage) objectType(name string) {
	stub.objects = true
	if stub.hasType(name) {
		return
	}
	stub.decls[name] = token.TYPE
	if stub.owners[name] == nil {
		stub.addHandle(name, "")
		return
	}
	fmt.Fprintf(stub, "\ntype %s struct {native any}", name)
}

// A callback can receive the original script object through a narrower
// interface. Reuse its granted methods, including any scalar conversions.
func (o *groupEmitter) declareHandle(receiver string, obj objectBinding, selected []string) error {
	name := obj.Interface
	if name == "" || len(obj.HandleMethods) == 0 {
		return fmt.Errorf("handle_methods requires an interface and at least one method")
	}
	if o.stub.decls[name] != token.ILLEGAL || name == scriptType(obj, receiver) {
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
		if name != o.classWork() && !o.used["callback:"+name] {
			return fmt.Errorf("%s: unused callback input %q", o.pkg.Path(), name)
		}
	}
	for _, name := range o.group.Handles {
		if name != o.classWork() && !o.used[name] {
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
			fmt.Fprintf(o.stub, "\nfunc New%s(v any) %[2]s { return %[2]s{native:Xgo%[3]s(v)} }", typ, scriptType(obj, typ), obj.Payload)
			return nil
		}
	}
	return o.emitCall("", fn, sig, false)
}

func (o *groupEmitter) usesAdapted(sig *types.Signature) bool {
	if len(o.group.Handles) == 0 && o.records.Len() == 0 && len(o.group.Scalars) == 0 &&
		len(o.g.scalars) == 0 && len(o.g.values) == 0 && !o.group.UnwrapAny && o.group.Unwrap == "" {
		return false
	}
	for i, tuple := range []*types.Tuple{sig.Params(), sig.Results()} {
		isParam := i == 0
		for v := range tuple.Variables() {
			t := v.Type()
			if o.handle(t) != "" {
				return true
			}
			if isParam {
				if _, _, ok := o.valueObjectParam(t); ok || o.recordMatch(t) != nil {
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
			} else if _, ok := o.valueObjectResult(t); ok || o.recordValueResult(t) != nil {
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
		obj, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || !obj.Exported() || !obj.IsAlias() {
			return fmt.Errorf("%s: expected an exported type alias", symbolKey(o.pkg, name))
		}
		if err := o.emitAlias(obj, false); err != nil {
			return err
		}
	}
	for _, obj := range o.autoTypes() {
		if !obj.IsAlias() {
			continue
		}
		if err := o.emitAlias(obj, true); err != nil {
			return err
		}
	}
	return nil
}

func (o *groupEmitter) emitAlias(obj *types.TypeName, auto bool) error {
	name := obj.Name()
	key := symbolKey(o.pkg, name)
	target := types.Unalias(obj.Type())
	var pkg *types.Package
	var ref string
	if vo, ok := o.g.values[target]; ok {
		pkg, ref = vo.pkg, vo.scriptType
	} else if rec, ok := o.g.records[target]; ok {
		pkg, ref = rec.pkg, rec.name
	} else if rec := o.recordValueResult(target); rec != nil {
		pkg, ref = o.pkg, rec.name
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

// Inferred helpers retain their defining package. Only manifest references
// need to resolve a short name among the packages granted to the script.
func (o *groupEmitter) unwrapFunc(receiver string) (string, error) {
	fn, target := o.group.Unwrap, o.unwrapPkg
	if receiver != "" {
		fn, target = o.group.Objects[receiver].Unwrap, nil
	}
	if fn == "" {
		return "", nil
	}
	if !validScriptFunc(fn) {
		return "", fmt.Errorf("invalid unwrap function %q", fn)
	}
	if name, helper, qualified := strings.Cut(fn, "."); qualified {
		var paths []string
		for path, pkg := range o.g.packages {
			if pkg.Name() == name {
				paths = append(paths, path)
			}
		}
		switch len(paths) {
		case 0:
			return "", fmt.Errorf("unknown package %q in unwrap function %q", name, fn)
		case 1:
			fn, target = helper, o.g.packages[paths[0]]
		default:
			slices.Sort(paths)
			return "", fmt.Errorf("ambiguous package %q in unwrap function %q: %s", name, fn, strings.Join(paths, ", "))
		}
	}
	if target == nil || target == o.pkg {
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

// Check the Go value returned by XgoNative before a direct type assertion.
func (stub *scriptPackage) checkNative(name string, want types.Type) error {
	if v := stub.owners[name]; v != nil && !types.AssignableTo(v.Type(), want) {
		return fmt.Errorf("script type %s wraps value %s, cannot provide %s", name, v.Name(), types.TypeString(want, types.RelativeTo(v.Pkg())))
	}
	return nil
}

func (o *groupEmitter) checkHandle(local string, t types.Type) error {
	name := strings.TrimPrefix(local, "*")
	obj, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !obj.Exported() {
		return fmt.Errorf("expected an exported local handle type, got %s", local)
	}
	if iface, ok := obj.Type().Underlying().(*types.Interface); ok {
		if !iface.IsMethodSet() {
			return fmt.Errorf("constraint interface cannot be used as a handle")
		}
		// A generated handle exposes XgoNative only on its pointer. A source
		// declaration or a value wrapper can provide it by value.
		v, receiver := o.stub.owners[local]
		if receiver && v == nil && (!o.stub.hasType(local) || o.stub.handles[local] != nil) {
			return fmt.Errorf("input interface %s cannot also be a concrete handle", local)
		}
	}
	return o.stub.checkNative(name, t)
}

func (o *groupEmitter) reservedMethod(receiver, method string) bool {
	return receiver != "" && (method == "XgoNative" || method == "XgoAttach" ||
		method == "XgoAddress" && o.group.Objects[receiver].Value)
}

// Keep the public method set, script operand and native receiver in sync.
// Only a private copy can have a separate writeback result.
type methodReceiver struct {
	target           string
	pointer          bool
	pass, init       string
	resolver, native string
	writeback        *valueObject
}

func (o *groupEmitter) planReceiver(name string, obj objectBinding, fn *types.Func, sig *types.Signature, mutating bool) methodReceiver {
	g := o.g
	if name == "" {
		return methodReceiver{target: g.importAlias(o.pkg)}
	}
	r := methodReceiver{pointer: true}
	if !obj.Value {
		r.pass = "p.XgoNative()"
		r.resolver = obj.Resolve
		if r.resolver == "" {
			g.handle = true
			r.resolver = "ixgenHandle[" + types.TypeString(sig.Recv().Type(), g.importAlias) + "]"
		}
		r.target = r.resolver + "(f.Any(0))"
		return r
	}
	r.target = "recv"
	// Selection through *T also finds methods of T.
	recv := fn.Signature().Recv().Type()
	_, ptr := types.Unalias(recv).(*types.Pointer)
	r.pointer = ptr || mutating
	vo, _ := o.valueObjectResult(o.pkg.Scope().Lookup(name).Type())
	if ptr && hasParameterType(sig.Params(), recv) {
		// A separate writeback could overwrite an alias of the receiver.
		ref := g.valuePointer(vo, 0, "p", vo.scriptType)
		r.pass, r.init = ref.pass, "recv := "+ref.read+"\n"
		return r
	}
	r.resolver = vo.resolver(g)
	if vo.resolve == "" && vo.packer == "" {
		r.native = g.importAlias(vo.pkg) + "." + vo.name
	}
	r.pass, r.init = "p.native", "recv := "+r.resolver+"(f.Any(0))\n"
	if mutating {
		r.writeback = &vo
	}
	return r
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
		fmt.Fprintf(o.stub, "\nfunc (p *%s) Set(v any) { if p!=nil {p.native=Xgo%s(v)} }", scriptType(obj, name), obj.Payload)
		return nil
	}
	typ := scriptType(obj, name)
	if name != "" && !obj.Value && obj.Resolve == "" {
		if err := o.stub.checkNative(typ, sig.Recv().Type()); err != nil {
			return err
		}
	}
	sym := objectSymbol(obj, name, method)
	r := o.planReceiver(name, obj, fn, sig, mutating)
	var params, nativeArgs, scriptArgs, slots []string
	if name != "" {
		scriptArgs, slots = []string{r.pass}, []string{"any"}
	}
	// Omit a source wrapper only if every argument and result has an
	// equivalent native projection. Native scalar conversions stay in Go.
	handle := o.stub.handles[typ]
	value := o.stub.nativeValues[typ]
	compatible := name == "" || !sig.Variadic()
	var unwrap string
	var inputs []string
	var callbacks []*scriptCallback
	var hasAny bool
	directArgs := !sig.Variadic()
	for i := range sig.Params().Len() {
		v := sig.Params().At(i)
		param := fmt.Sprintf("a%d", i)
		arg, err := o.argument(v, len(slots), param, name, method)
		if err != nil {
			return fmt.Errorf("parameter %d: %w", i+1, err)
		}
		if arg.decl != arg.slot {
			input := o.stub.projectInput(arg)
			if arg.callback != nil {
				callbacks = append(callbacks, arg.callback)
			}
			compatible = compatible && handle != nil && input != ""
			if compatible {
				for len(inputs) < i {
					inputs = append(inputs, "")
				}
				inputs = append(inputs, input)
			}
		}
		if arg.slot == "any" && !arg.record {
			// Opaque arguments must agree on the same unwrapping function.
			compatible = compatible && (!hasAny || unwrap == arg.unwrap) &&
				(arg.pass == param || token.IsIdentifier(arg.unwrap))
			unwrap, hasAny = arg.unwrap, true
		} else if !arg.record && arg.callback == nil {
			compatible = compatible && arg.pass == param
		}
		directArgs = directArgs && arg.direct
		params = append(params, param+" "+parameterType(sig, i, arg.decl))
		scriptArgs = append(scriptArgs, arg.pass)
		slots = append(slots, arg.slot)
		nativeArgs = append(nativeArgs, arg.read)
	}
	call := nativeCall(r.target+"."+method, nativeArgs, sig.Variadic())
	pass := sym + "(" + strings.Join(scriptArgs, ",") + ")"
	result, err := o.results(sig.Results(), pass, call, r.writeback)
	if err != nil {
		return err
	}
	// Native functions already match a direct scalar ABI. Value methods
	// use an adapter, which can also return a packed local payload.
	direct := directArgs && result.direct && (name == "" || obj.Value && r.resolver != "") && directAdapter(slots, result.slots, false)
	if direct && obj.Value && result.packed.packer != "" {
		result.pass = "return " + result.packed.scriptType + "{native:" + pass + "}"
	}
	decl := method + "(" + strings.Join(params, ",") + ")" + result.decl
	entry := o.recordMethod(name, method, decl)
	if name != "" {
		if r.pointer {
			typ = "*" + typ
		}
		decl = "(p " + typ + ") " + decl
	}
	prefix, prefixed := strings.CutSuffix(sym, method)
	wrapped, supported := result.nativeResult(o.stub, r.writeback != nil)
	// Package functions with the same public and register signatures
	// already perform every conversion in their generated Go adapter.
	public := name == "" && compatible && supported && unwrap == "" && wrapped == ""
	key := symbolKey(pkg, method)
	if !public {
		key, err = g.claimGenerated(pkg, sym)
		if err != nil {
			return err
		}
	}
	switch {
	case public:
		if sig.Variadic() {
			last := len(slots) - 1
			slots[last] = parameterType(sig, last, slots[last])
		}
	case compatible && supported && handle != nil && prefixed:
		entry.handle, entry.prefix, entry.unwrap, entry.result, entry.inputs = handle, prefix, unwrap, wrapped, inputs
		if len(inputs) > 0 && (unwrap != "" || len(callbacks) != 0) {
			entry.fallback = fmt.Sprintf("\nfunc %s { %s }", decl, result.pass)
			entry.callbacks = callbacks
		}
	case compatible && supported && value != nil && sym == value.Prefix+method && r.resolver != "" && !hasCallback(fn):
		value.Methods = append(value.Methods, ixgo2.NativeMethod{
			Name: method, Unwrap: unwrap, Result: wrapped, Writeback: r.writeback != nil, Pointer: r.pointer,
		})
	default:
		o.stub.writeMethod(fmt.Sprintf("\nfunc %s { %s }", decl, result.pass), callbacks)
	}
	if g.contracts != nil {
		// Include every nontrivial conversion even when the compiler
		// supplies its implementation.
		if !public && (entry == nil || entry.handle == nil || unwrap != "" || wrapped != "" || len(inputs) != 0) {
			decl += "{" + result.pass + "}"
		}
		g.contracts[key] = bindingContract{script: decl}
	}
	switch {
	case r.native != "" && !direct && len(slots) == 1 && result.getter != "":
		fmt.Fprintf(&g.calls, "%q:ixgo2.ValueGetter(func(recv %s)%s{return recv.%s()},ixgo2.CallFrame.Set%s),\n", key, r.native, result.slots[0], method, result.getter)
	case direct && obj.Value:
		g.emitDirectValueCall(key, method, slots, &result, r)
	case direct && name == "" && result.packed.packer == "":
		fmt.Fprintf(&g.calls, "%q: %s.%s,\n", key, r.target, method)
	case name == "" && o.group.Unwrap != "" && pairPredicate(fn.Signature()):
		fmt.Fprintf(&g.calls, "%q:ixgo2.HostPredicate(%s.%s),\n", key, r.target, method)
	default:
		if bind := o.classes.methodBinder(method, sig, slots, result.slots, obj.Value); bind != "" {
			recv := types.TypeString(sig.Recv().Type(), g.importAlias)
			fmt.Fprintf(g.sharedCalls(), "%q:ixgo2.%s(%s,(%s).%s),\n", key, bind, r.resolver, recv, method)
			return nil
		}
		fmt.Fprintf(&g.calls, "%q:ixgo2.HostFunc[func(%s)%s](func(f ixgo2.CallFrame){%s%s}),\n", key, strings.Join(slots, ","), resultList(result.slots), r.init, result.call)
	}
	return nil
}

// Share only adapters whose native argument kinds match the script slots.
// Explicit width changes, checked enums and scoped exits need their own frame.
func (c *classExport) methodBinder(method string, sig *types.Signature, slots, results []string, value bool) string {
	if sig.Recv() == nil || value || sig.Variadic() || sig.Params().Len() > 3 {
		return ""
	}
	if c != nil && slices.ContainsFunc(c.exits, func(exit classExit) bool { return exit.method == method }) {
		return ""
	}
	mask := 0
	for i := range sig.Params().Len() {
		param := sig.Params().At(i)
		if types.Identical(param.Type(), anyType) {
			mask |= 1 << i
		} else if !bindingScalar(param.Type(), slots[i+1]) {
			return ""
		}
	}
	if sig.Results().Len() != 0 {
		if mask != 0 || sig.Params().Len() > 1 || sig.Results().Len() != 1 || len(results) != 1 || !bindingScalar(sig.Results().At(0).Type(), results[0]) {
			return ""
		}
		return [...]string{"BindGetter", "BindQuery"}[sig.Params().Len()]
	}
	switch sig.Params().Len() {
	case 0:
		return "BindCommand"
	case 1:
		return [...]string{"BindCommandArg", "BindCommandAny"}[mask]
	case 2:
		return [...]string{"BindCommand2", "BindCommandAnyArg", "BindCommandArgAny", "BindCommand2Any"}[mask]
	case 3:
		if mask == 0 {
			return "BindCommand3"
		}
	}
	return ""
}

func bindingScalar(t types.Type, slot string) bool {
	if named, ok := types.Unalias(t).(*types.Named); ok && !named.Obj().Exported() {
		return false
	}
	b, ok := t.Underlying().(*types.Basic)
	if !ok || b.Name() != slot {
		return false
	}
	switch b.Kind() {
	case types.Int, types.Int64, types.Bool, types.Float64, types.String:
		return true
	}
	return false
}

func pairPredicate(sig *types.Signature) bool {
	return sig.TypeParams().Len() == 0 &&
		tupleMatches(sig.Params(), anyType, anyType) && tupleMatches(sig.Results(), types.Typ[types.Bool])
}

func (o *groupEmitter) recordMethod(name, method, decl string) *scriptMethod {
	if name == "" {
		return nil
	}
	if o.stub.methods == nil {
		o.stub.methods = make(map[string]*scriptMethod)
	}
	m := &scriptMethod{name: method, signature: decl}
	o.stub.methods[name+"."+method] = m
	return m
}

func (g *generator) emitDirectValueCall(key, method string, slots []string, result *methodResults, r methodReceiver) {
	// Keep the same native signature for ordinary calls and existing images.
	if r.native != "" && len(slots) == 2 && len(result.slots) == 1 {
		if r.writeback != nil {
			fmt.Fprintf(&g.calls, "%q:ixgo2.ValueUpdate(func(recv %s,v %s)%s{recv.%s(v);return recv}),\n", key, r.native, slots[1], r.native, method)
		} else {
			body := result.packed.pack("recv." + method + "(v)")
			fmt.Fprintf(&g.calls, "%q:ixgo2.ValueQuery(func(recv %s,v %s)%s{return %s}),\n", key, r.native, slots[1], result.slots[0], body)
		}
		return
	}
	resolver := r.resolver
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
	if r.writeback != nil {
		body += ";return " + r.writeback.pack("recv")
	} else if len(result.slots) != 0 {
		body = "return " + result.packed.pack(body)
	}
	fmt.Fprintf(&g.calls, "%q:func(%s)%s{recv:=%s(%s);%s},\n",
		key, strings.Join(params, ","), resultList(result.slots), resolver, args[0], body)
}

// Wildcards expand to exported functions and literal constants.
func (o *groupEmitter) checkSymbol(obj types.Object) error {
	if c, ok := obj.(*types.Const); ok {
		_, err := constantDecl(c, true)
		return err
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return fmt.Errorf("unsupported package symbol %s", obj.Name())
	}
	if fn.Pkg().Name() == "main" {
		return fmt.Errorf("cannot import a command package")
	}
	if entryClass(fn) != "" {
		if o.stub != nil && o.stub.decls[fn.Name()] == token.FUNC {
			return fmt.Errorf("already provided by script")
		}
		return nil
	}
	sig := fn.Signature()
	if sig.TypeParams().Len() != 0 || !o.usesAdapted(sig) {
		_, err := plainSignature(sig, true)
		return err
	}
	if _, marked := o.group.Effects[fn.Name()]; marked {
		return fmt.Errorf("intrinsic cannot use an adapted signature")
	}
	return o.checkSignature("", fn.Name(), sig)
}

func (o *groupEmitter) checkSignature(receiver, method string, sig *types.Signature) error {
	if o.reservedMethod(receiver, method) {
		return fmt.Errorf("reserved object method %s", method)
	}
	for i := range sig.Params().Len() {
		t := sig.Params().At(i).Type()
		if !o.supportsParam(t) {
			return fmt.Errorf("unsupported parameter %d of type %s", i+1, t)
		}
	}
	for i := range sig.Results().Len() {
		t := sig.Results().At(i).Type()
		if !o.supportsResult(t) {
			return fmt.Errorf("unsupported result %d of type %s", i+1, t)
		}
	}
	return nil
}

func (o *groupEmitter) supportsParam(raw types.Type) bool {
	t, slot := o.resolve(raw)
	if cb, ok := t.Underlying().(*types.Signature); ok {
		return o.supportsCallback(cb)
	}
	if list, ok := types.Unalias(t).(*types.Slice); ok {
		elem := o.callbackSlot(list.Elem())
		return elem.slice().name != ""
	}
	if slot.box == "Any" {
		return true
	}
	if o.recordMatch(t) != nil {
		return true
	}
	if _, _, ok := o.valueObjectParam(t); ok {
		return true
	}
	if local := o.handle(t); local != "" {
		return o.checkHandle(local, t) == nil
	}
	if !slot.converts(t) {
		return slot.name != ""
	}
	return o.scalarConversion(t, nil) != "" || len(o.enumLiterals(t, slot)) != 0
}

// An unexported integer type cannot be named outside its package. Infer
// it only from the explicitly granted constants of that exact type.
func (o *groupEmitter) enumLiterals(t types.Type, slot slotType) []string {
	if slot.name != "int" {
		return nil
	}
	var names []string
	for _, name := range o.group.Literals {
		c, ok := o.pkg.Scope().Lookup(name).(*types.Const)
		if ok && c.Exported() && types.Identical(c.Type(), t) {
			names = append(names, name)
		}
	}
	return names
}

func (o *groupEmitter) supportsResult(t types.Type) bool {
	if o.recordValueResult(t) != nil {
		return true
	}
	if _, ok := o.valueObjectResult(t); ok {
		return true
	}
	if handle := o.handle(t); handle != "" {
		if o.stub == nil {
			return false
		}
		_, err := o.resultImplementations(t, handle)
		return err == nil
	}
	_, slot := o.resolve(t)
	return slot.name != ""
}

type methodArgument struct {
	callback               *scriptCallback
	record                 bool
	decl, slot, pass, read string
	unwrap                 string
	direct                 bool
}

func (s *scriptPackage) projectInput(arg methodArgument) string {
	if arg.record {
		return arg.decl
	}
	name := arg.decl
	if arg.callback != nil {
		name = arg.callback.input
	} else if arg.unwrap == "" {
		return ""
	}
	if s.interfaces[name].handle {
		return name
	}
	return ""
}

func (g *generator) readHandle(typ string, index int) string {
	g.handle = true
	return fmt.Sprintf("ixgenHandle[%s](f.Any(%d))", typ, index)
}

func (o *groupEmitter) useForward(receiver, method, param string) bool {
	arg := method + "." + param
	if param == "" || param == "_" || !slices.Contains(o.group.Objects[receiver].Forward, arg) {
		return false
	}
	o.used[receiver+"."+arg] = true
	return true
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
		if o.group.UnwrapAny && types.Identical(list.Elem(), anyType) && !o.useForward(receiver, method, v.Name()) {
			o.stub.unwrapSlice = true
			arg.pass = "ixgenArguments(" + param + ")"
		}
		return arg, nil
	}
	if slot.box == "Any" {
		fn, err := o.unwrapFunc(receiver)
		if err != nil {
			return methodArgument{}, err
		}
		direct := receiver != "" || fn == ""
		if fn == "" && o.group.UnwrapAny && !o.useForward(receiver, method, v.Name()) {
			o.enableUnwrap()
			fn = "ixgenArgument"
		}
		pass := param
		if fn != "" {
			pass = fn + "(" + param + ")"
		}
		// A package unwrap can leave a script pointer unchanged. Preserve
		// it with CallFrame.Any instead of borrowing native data.
		return methodArgument{decl: slot.name, slot: slot.name, pass: pass, read: slot.read(index), unwrap: fn, direct: direct}, nil
	}
	if rec := o.recordMatch(t); rec != nil {
		o.used["record:"+rec.entry] = true
		read := g.readHandle(rec.goExpr(g.importAlias(pkg)), index)
		return methodArgument{record: true, decl: rec.entry, slot: "any", pass: param + ".XgoNative()", read: read}, nil
	}
	if vo, isPtr, ok := o.valueObjectParam(t); ok {
		decl := o.valueTypeRef(vo)
		if isPtr {
			return g.valuePointer(vo, index, param, decl), nil
		}
		goType := g.importAlias(vo.pkg) + "." + vo.name
		return methodArgument{decl: decl, slot: "any", pass: param + ".XgoNative()", read: g.readHandle(goType, index)}, nil
	}
	if local := o.handle(t); local != "" {
		if err := o.checkHandle(local, t); err != nil {
			return methodArgument{}, err
		}
		o.used[local] = true
		arg := methodArgument{decl: local, slot: "any", pass: param + ".XgoNative()", read: g.readHandle(types.TypeString(t, g.importAlias), index)}
		if types.IsInterface(t) {
			o.enableUnwrap()
			arg.pass = "ixgenArgument(" + param + ")"
			arg.unwrap = "ixgenArgument"
		}
		return arg, nil
	}
	if slot.name == "" {
		return methodArgument{}, fmt.Errorf("unsupported type %s", t)
	}
	arg := methodArgument{decl: slot.name, slot: slot.name, pass: param, read: slot.read(index)}
	if !slot.converts(t) {
		arg.direct = slot.basic != nil
		return arg, nil
	}
	if native := o.scalarConversion(t, g.importAlias); native != "" {
		arg.read = native + "(" + arg.read + ")"
		return arg, nil
	}
	choices := o.enumLiterals(t, slot)
	if len(choices) == 0 {
		return methodArgument{}, fmt.Errorf("cannot construct %s from selected constants", t)
	}
	for i, name := range choices {
		choices[i] = g.importAlias(pkg) + "." + name
	}
	g.enum = true
	arg.read = "ixgenEnum(" + arg.read + "," + strings.Join(choices, ",") + ")"
	return arg, nil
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
	var scalars map[string]string
	for name, obj := range o.autoTypes() {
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
