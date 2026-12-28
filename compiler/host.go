package compiler

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/internal/vm"
	"github.com/joeykchen/ixgo2/runtime"
)

// Only the compiler needs script declarations and linkname alternatives.
// The image loader binds the native adapter directly.
type declaredHost struct {
	engine.Host
	signature *types.Signature
	linked    *declaredHost
	address   any
	value     error
	control   engine.Opcode
}

func variableType(v any) types.Type {
	t := reflect.TypeOf(v)
	if hostabi.IsVariable(t) {
		return types.Universe.Lookup(t.Elem().Kind().String()).Type()
	}
	return nil
}

func validBindingName(name string) bool {
	return name != "_" && name != "init" && token.IsIdentifier(name)
}

// Compare a checked script signature with a native adapter declaration.
// Keeping this check in one place preserves aliases and named parameter types.
func sameHostSignature(typ types.Type, sig *types.Signature) bool {
	want, ok := typ.(*types.Signature)
	return ok && sig != nil && types.Identical(want, sig)
}

func singleResult(sig *types.Signature) (types.Type, bool) {
	if sig == nil || sig.Results().Len() != 1 {
		return nil, false
	}
	return sig.Results().At(0).Type(), true
}

func bindFunc(name string, value any) (declaredHost, error) {
	return importedNames{}.bindFunc(name, value, nil)
}

// A native type may be interpreted through two different import views.
type hostSignature struct {
	native reflect.Type
	abi    bool
}

func (m importedNames) bindFunc(name string, value any, signatures map[hostSignature]*types.Signature) (declaredHost, error) {
	if _, ok := value.(runtime.Yield); ok {
		return declaredHost{control: engine.OpYield, signature: types.NewSignatureType(nil, nil, nil, nil, nil, false)}, nil
	}
	h, err := engine.BindNative(name, value)
	if err != nil {
		return declaredHost{}, err
	}
	if signatures == nil || h.Native == nil {
		return m.declareHost(h), nil
	}
	// Only the immutable signature is shared. Each host keeps its own
	// validated implementation, effects and image identity.
	key := hostSignature{h.Native, h.ABI}
	if sig := signatures[key]; sig != nil {
		return declaredHost{Host: h, signature: sig}, nil
	}
	decl := m.declareHost(h)
	// Keep small groups of related adapters without growing the table
	// when every signature is different.
	if len(signatures) == 8 {
		clear(signatures)
	}
	signatures[key] = decl.signature
	return decl, nil
}

// Type checking uses the same validated ABI as bytecode loading.
func (m importedNames) declareHost(h engine.Host) declaredHost {
	d := declaredHost{Host: h}
	if h.Native == nil {
		return d
	}
	if !h.ABI {
		m = adapterNames()
	} else if m.named == nil {
		m = newImportedNames()
	}
	d.signature = m.signature(h.Native, nil)
	return d
}

type libraries map[string]*types.Package

func (l libraries) ensure(path string, b *compileBindings) *types.Package {
	if pkg := l[path]; pkg != nil {
		return pkg
	}
	// Unused bindings need a valid identifier but no import name. Avoid
	// parsing every registered declaration when a script uses only a few.
	name := packageName(path)
	if resolve := b.nativeName; resolve != nil && (b.reached.Has(path) || !token.IsIdentifier(name)) {
		name = cmp.Or(resolve(path), name)
	}
	pkg := types.NewPackage(path, name)
	l[path] = pkg
	return pkg
}

func (l libraries) Import(name string) (*types.Package, error) {
	// go/types folds layout intrinsics without evaluating the operand.
	// This imports type information only. Runtime pointer operations
	// still require an explicitly supported instruction.
	if name == "unsafe" {
		return types.Unsafe, nil
	}
	if p := l[name]; p != nil {
		return p, nil
	}
	return nil, errors.New("not found package")
}

func (c *compiler) register(pkg *types.Package, libs libraries, bindings runtime.Bindings, supplied *compileBindings, names importedNames) error {
	c.bindHostMethods(names, supplied.hosts)
	signatures := make(map[hostSignature]*types.Signature)
	// Native queries allocate function IDs during registration.
	// Use the same name order for every build of a given binding set.
	for _, name := range hostabi.SortedNames(bindings) {
		value := bindings[name]
		target, sym := pkg, name
		pair, override := value.(runtime.LinkBinding)
		if override {
			value = pair.Default
		}
		if j := strings.LastIndexByte(name, '.'); j >= 0 {
			prefix := name[:j]
			switch v := standard[prefix][name].(type) {
			case controlOp, libraryType, libraryInteger, engine.LibraryError, *libraryFunction:
				if value != v {
					return fmt.Errorf("cannot replace reserved binding %s", name)
				}
			}
			// Link-only functions do not create an import or a visible
			// package member, even when the linked name is exported.
			if override && pair.Default == nil {
				if err := c.addLinkFunc(name, pair.Target); err != nil {
					return err
				}
				continue
			}
			sym = name[j+1:]
			target = libs.ensure(prefix, supplied)
			_, query := value.(*libraryFunction)
			if !token.IsIdentifier(target.Name()) || !token.IsExported(sym) && !query && variableType(value) == nil {
				return fmt.Errorf("invalid binding %q", name)
			}
		}
		if !validBindingName(sym) {
			return fmt.Errorf("invalid binding %q", name)
		}
		var obj types.Object
		switch v := value.(type) {
		case engine.LibraryError:
			obj = types.NewVar(0, target, sym, types.Universe.Lookup("error").Type())
			c.hosts[obj] = declaredHost{value: v.Err}
		case *libraryFunction:
			fn := types.NewFunc(0, target, sym, v.sig)
			c.funcs[fn] = c.queryFrame(0, fn, v.run)
			obj = fn
		case libraryInteger:
			obj = types.NewConst(0, target, sym, v.typ, constant.MakeInt64(v.n))
		case libraryType:
			obj = types.NewTypeName(0, target, sym, v.typ)
		case libraryDecimal:
			obj = types.NewConst(0, target, sym, types.Typ[types.UntypedFloat], constant.MakeFromLiteral(string(v), token.FLOAT, 0))
		case int, int64:
			obj = types.NewConst(0, target, sym, types.Typ[types.UntypedInt], constant.MakeInt64(reflect.ValueOf(v).Int()))
		case uint64:
			obj = types.NewConst(0, target, sym, types.Typ[types.UntypedInt], constant.MakeUint64(v))
		case float64:
			n := constant.MakeFloat64(v)
			if n.Kind() == constant.Unknown {
				return fmt.Errorf("%s: invalid constant", name)
			}
			obj = types.NewConst(0, target, sym, types.Typ[types.UntypedFloat], n)
		case bool:
			obj = types.NewConst(0, target, sym, types.Typ[types.UntypedBool], constant.MakeBool(v))
		case string:
			obj = types.NewConst(0, target, sym, types.Typ[types.UntypedString], constant.MakeString(v))
		case controlOp:
			op := engine.Opcode(v)
			var params, results *types.Tuple
			switch op {
			case engine.OpExit:
				params = types.NewTuple(types.NewParam(0, target, "code", types.Typ[types.Int]))
			case engine.OpNumGoroutine:
				results = types.NewTuple(types.NewParam(0, target, "", types.Typ[types.Int]))
			}
			obj = types.NewFunc(0, target, sym, types.NewSignatureType(nil, nil, nil, params, results, false))
			c.hosts[obj] = declaredHost{control: op}
		default:
			if typ := variableType(v); typ != nil {
				if reflect.ValueOf(v).IsNil() {
					return fmt.Errorf("%s: nil variable address", name)
				}
				obj = types.NewVar(0, target, sym, typ)
				origin := engine.HostOrigin{Name: name, External: true, Signature: reflect.TypeOf(v).String()}
				c.hosts[obj] = declaredHost{Host: engine.Host{Origin: origin}, address: v}
				break
			}
			h, err := names.bindFunc(name, value, signatures)
			if err != nil {
				return err
			}
			// The builtin printers already have declarations in the universe.
			sig := h.signature
			if sig == nil {
				c.hosts[types.Universe.Lookup(name)] = h
				continue
			}
			if h.CanWrap() {
				supplied.inspectNativeData(value)
			}
			obj = types.NewFunc(0, target, sym, sig)
			if h.Callback != nil && override {
				return fmt.Errorf("%s: cannot link a callback", name)
			}
			_, h.Origin.External = supplied.hosts[name]
			// A bound alias of reflect.TypeOf may be the only use of reflection.
			if result, ok := singleResult(sig); c.localTypes == nil && ok && result == reflectedType {
				c.localTypes = make(map[*types.TypeName]localType)
			}
			c.hosts[obj] = h
		}
		if override {
			h := c.hosts[obj]
			h.linked = h.linkTarget(name, obj.Type(), pair.Target)
			if h.linked == nil {
				return fmt.Errorf("%s: incompatible link binding", name)
			}
			c.hosts[obj] = h
		}
		if target.Scope().Insert(obj) != nil {
			return fmt.Errorf("duplicate binding %q", name)
		}
	}
	return nil
}

// A callback is a script frame. Register its signature immediately but
// emit the wrapper only on first use, including values and linkname targets.
func (c *compiler) resolveHost(obj types.Object) (declaredHost, bool) {
	h, ok := c.hosts[obj]
	if h.Callback == nil {
		return h, ok
	}
	c.newHostEmitter(h.Origin.Name, 0, obj).wrapper(0, h, h.signature)
	delete(c.hosts, obj) // Further references resolve through funcs.
	return declaredHost{}, false
}

// Both newly registered functions and replacements for source declarations
// can receive boxed values. Inspect their Go signatures before lowering any
// package, since an earlier package may define the struct being passed.
func (b *compileBindings) inspectNativeData(value any) {
	if b.nativeData {
		return
	}
	switch v := value.(type) {
	case engine.ValueMethod:
		b.nativeData = true
		return
	case runtime.HostSpec:
		value = v.GoFunc
	case engine.FormatBinding:
		value = v.Fn
	}
	fn := reflect.TypeOf(value)
	if fn == nil || fn.Kind() != reflect.Func {
		return
	}
	// A typed pointer can come back boxed through a callback. Its type
	// descriptor is needed only when this host can borrow such an address.
	// Index the parameters so an iterator closure cannot retain the build state.
	var pointer, boxedCallback bool
	for i := range fn.NumIn() {
		t := fn.In(i)
		if t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Interface:
			b.nativeData = true
			return
		case reflect.Pointer:
			pointer = true
		case reflect.Func:
			for j := range t.NumIn() {
				if t.In(j) == reflect.TypeFor[any]() {
					boxedCallback = true
					break
				}
			}
		}
	}
	b.nativeData = pointer && boxedCallback
}

func (h declaredHost) linkTarget(name string, typ types.Type, v any) *declaredHost {
	if h.address != nil && reflect.TypeOf(v) == reflect.TypeOf(h.address) && !reflect.ValueOf(v).IsNil() {
		return &declaredHost{Host: h.Host, address: v}
	}
	if h.Call != nil {
		alt, err := bindFunc(name, v)
		if err == nil && alt.Call != nil && sameHostSignature(typ, alt.signature) {
			return &alt
		}
	}
	return nil
}

// Keep original declarations during type checking. Replacing the function
// body instead of patching individual call sites also covers Bind and defer.
func (b *compileBindings) overrides(files []*ast.File, prefix string) map[*ast.FuncDecl]any {
	var overrides map[*ast.FuncDecl]any
	if len(b.hosts) == 0 {
		return nil
	}
	for _, file := range files {
		for _, decl := range file.Decls {
			d, ok := decl.(*ast.FuncDecl)
			if !ok || d.Recv != nil || d.Name.Name == "init" || d.Name.Name == "_" {
				continue
			}
			name := prefix + d.Name.Name
			replacement, found := b.hosts[name]
			if _, linked := replacement.(runtime.LinkBinding); prefix != "" && (linked || !d.Name.IsExported()) {
				continue
			}
			if _, redirect := replacement.(engine.BuiltinOutput); !found || redirect {
				continue
			}
			if overrides == nil {
				overrides = make(map[*ast.FuncDecl]any)
			}
			overrides[d] = replacement
			b.inspectNativeData(replacement)
			b.remove(name)
		}
	}
	return overrides
}

func overrideName(obj types.Object) string {
	if pkg := obj.Pkg(); pkg.Path() != scriptPath {
		return pkg.Path() + "." + obj.Name()
	}
	return obj.Name()
}

func (c *compiler) compileOverride(d *ast.FuncDecl, replacement any) error {
	obj, pos := c.info.Defs[d.Name], d.Pos()
	if s := c.p.Symbols; s != nil && c.step != nil && d.Body == nil {
		if s.Externals == nil {
			s.Externals = make(map[engine.Reg]bool)
		}
		s.Externals[c.funcs[obj]] = true
	}
	if fn, ok := replacement.(runtime.DirectFunc); ok {
		c.directWrapper(pos, obj, fn, engine.HostOrigin{Name: overrideName(obj), External: true})
		return nil
	}
	if hostabi.IsStructFactory(replacement) {
		return c.compileFactory(pos, obj, replacement)
	}
	native, method, err := engine.BindOverride(overrideName(obj), replacement)
	if err != nil {
		return err
	}
	h := (importedNames{}).declareHost(native)
	sig := h.signature
	if method != "" {
		// Only the script sees func(any). The native host receives func().
		sig = (importedNames{}).signature(reflect.TypeFor[func(any)](), nil)
		h.Callback.Method = c.methodCallback(pos, method)
	}
	if !h.CanWrap() || !sameHostSignature(obj.Type(), sig) {
		return fmt.Errorf("%s: replacement for %s requires a host function matching %s", c.p.Files.Position(pos), obj.Name(), obj.Type())
	}
	c.newEmitter(c.funcs[obj]).wrapper(pos, h, sig)
	return nil
}

func (c *compiler) newHostEmitter(name string, pos token.Pos, obj types.Object) *emitter {
	id := c.addFunction(name, pos)
	c.funcs[obj] = id
	return c.newEmitter(id)
}

// Keep a single wrapper for a native function whose value escapes. Direct
// calls still use the host adapter without an intermediate script frame.
func (b *emitter) hostValue(pos token.Pos, obj types.Object, h declaredHost) engine.Reg {
	if h.address != nil {
		return b.readRef(pos, b.hostAddress(pos, h), 0)
	}
	if h.value != nil {
		return b.literal(pos, engine.Slot{X: h.value})
	}
	if h.Call == nil && h.control == 0 && !h.canWrapFormat() {
		b.fail(pos, "unsupported host function value %s", obj.Name())
	}
	id, ok := b.funcs[obj]
	if !ok {
		child := b.newHostEmitter(obj.Name(), pos, obj)
		child.f.HostWrap = h.Call != nil || h.Boxed != nil
		child.wrapper(pos, h, obj.Type().(*types.Signature))
		id = child.f.ID
	}
	return b.makeFunction(pos, id, obj.Type())
}

// Explicit replacements of fmt.Print and fmt.Printf take the same spread
// arguments as the standard bindings, without their script formatter.
func (h declaredHost) canWrapFormat() bool {
	return h.Formatted || h.Native == reflect.TypeFor[func(...any) (int, error)]() ||
		h.Native == reflect.TypeFor[func(string, ...any) (int, error)]()
}

// Synthetic wrappers have a normal signature but no source locals.
func (b *emitter) wrapperSignature(pos token.Pos, sig *types.Signature) int {
	b.f.Variadic = sig.Variadic()
	for param := range sig.Params().Variables() {
		b.addParam(pos, param.Type())
	}
	for result := range sig.Results().Variables() {
		b.addResult(pos, result.Type())
	}
	return len(b.f.Params)
}

// A linkname alias or method callback may expose a different script signature.
func (b *emitter) wrapper(pos token.Pos, h declaredHost, sig *types.Signature) {
	n := b.wrapperSignature(pos, sig)
	if h.Callback != nil {
		b.f.CallbackBody(pos, h.Callback)
		return
	}
	if h.control != 0 {
		b.emit(pos, h.control, 0, 0, 0)
		b.finish(pos)
		return
	}
	dst := b.reserve(pos, len(b.f.Results))
	var plan engine.HostCall
	if h.Boxed != nil {
		plan.Boxed = b.formatWindow(pos, &h, 0)
	} else if n == 2 {
		plan.Y = 1
	}
	b.boundCall(pos, dst, plan, h)
	b.finishWithResult(pos, dst)
}

// HasDirectAdapter reports whether the runtime can call an exact Go
// function type directly from registers. Binding generators can omit
// their own wrapper even when the adapter has no word specialization.
func HasDirectAdapter(t reflect.Type) bool {
	return t != nil && t.Kind() == reflect.Func && engine.Adapt(reflect.Zero(t).Interface()).Call != nil
}

// FuncSignatures returns fresh declarations for unqualified host functions.
// A frontend can use them to resolve names before lowering to Go. Qualified
// symbols and adapters that require a source declaration are omitted.
func FuncSignatures(b runtime.Bindings) (map[string]*types.Signature, error) {
	var funcs map[string]*types.Signature
	// A direct adapter can expose built-in scalars in place of named Go
	// types. Reuse its validated ABI and give each name fresh variables.
	direct := make(map[reflect.Type]reflect.Type)
	var names importedNames
	for name, value := range b {
		value = signatureBinding(name, value)
		if value == nil {
			continue
		}
		if funcs == nil {
			funcs = make(map[string]*types.Signature, signatureCapacity(b))
		}
		t := reflect.TypeOf(value)
		if native := direct[t]; native != nil && !reflect.ValueOf(value).IsNil() {
			if names.named == nil {
				names = adapterNames()
			}
			funcs[name] = names.signature(native, nil)
			continue
		}
		h, err := bindFunc(name, value)
		if err != nil {
			return nil, err
		}
		if !h.ABI && t.Kind() == reflect.Func && len(b) > 1 {
			direct[t] = h.Native
		}
		funcs[name] = h.signature
	}
	return funcs, nil
}

// Size dense builtin tables up front. Stop estimating at the first
// excluded symbol so large imported packages need only one full scan.
func signatureCapacity(b runtime.Bindings) int {
	if len(b) > 8 {
		for name, value := range b {
			if signatureBinding(name, value) == nil {
				return 0
			}
		}
	}
	return len(b)
}

func signatureBinding(name string, value any) any {
	if !validBindingName(name) {
		return nil
	}
	if link, ok := value.(runtime.LinkBinding); ok {
		value = link.Default
	}
	switch value.(type) {
	case runtime.DirectFunc, runtime.DirectMethod:
		return nil
	case runtime.Procedure, runtime.HostSpec, runtime.Yield, engine.InstanceBinding, engine.ValueMethod:
		return value
	}
	if reflect.ValueOf(value).Kind() == reflect.Func && !hostabi.IsStructFactory(value) {
		return value
	}
	return nil
}

// Direct adapters expose both host views of reflect.Type as the script
// interface. Their remaining parameters are built-ins or slices of them.
func adapterNames() importedNames {
	m := newImportedNames()
	m.named = map[reflect.Type]*types.Named{
		reflect.TypeFor[runtime.Type](): reflectedType,
		reflect.TypeFor[reflect.Type](): reflectedType,
	}
	return m
}

// Registering a record alone does not expose its methods. An explicitly
// registered interface authorizes just its method set on matching records.
func (c *compiler) bindHostMethods(m importedNames, supplied runtime.Bindings) {
	methods := engine.ContractMethods(supplied)
	for _, key := range hostabi.SortedNames(methods) {
		method := methods[key]
		recv := method.Type.In(0)
		if recv.Kind() == reflect.Pointer {
			recv = recv.Elem()
		}
		named := m.named[recv]
		if named == nil {
			continue
		}
		h, err := m.bindFunc(key, method.Func.Interface(), nil)
		if err != nil || h.Call == nil {
			continue
		}
		// The adapter takes the receiver as its first argument. Reuse its
		// checked parameter and result types in the method declaration.
		params := slices.Collect(h.signature.Params().Variables())
		sig := types.NewSignatureType(params[0], nil, nil, types.NewTuple(params[1:]...), h.signature.Results(), h.signature.Variadic())
		fn := types.NewFunc(0, named.Obj().Pkg(), method.Name, sig)
		named.AddMethod(fn)
		c.newHostEmitter(key, 0, fn).wrapper(0, h, h.signature)
	}
}

func (c *compiler) directKind(pos token.Pos, name string, t types.Type) engine.Kind {
	k := c.kind(t, pos)
	if !engine.ValidDirectKind(k) {
		c.fail(pos, "unsupported type %v in direct binding %s", t, name)
	}
	return k
}

func directSignature(sig *types.Signature) bool {
	return gofront.TypeParamCount(sig) == 0 && sig.Results().Len() <= 1
}

func (c *compiler) directFieldKinds(pos token.Pos, owner string, st *types.Struct, validate func(int, *types.Var) (engine.Kind, error)) ([]engine.Kind, error) {
	fields := make([]engine.Kind, st.NumFields())
	for i := range fields {
		field := st.Field(i)
		if validate != nil {
			kind, err := validate(i, field)
			if err != nil {
				return nil, err
			}
			if kind != engine.Void {
				fields[i] = kind
				continue
			}
		}
		fields[i] = c.directKind(pos, owner, field.Type())
	}
	return fields, nil
}

func (c *compiler) directParam(pos token.Pos, obj types.Object, typ types.Type) engine.DirectParam {
	t := typ
	ptr, pointer := t.Underlying().(*types.Pointer)
	if pointer {
		t = ptr.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return engine.DirectParam{Kind: c.directKind(pos, obj.Name(), typ)}
	}
	fields, err := c.directFieldKinds(pos, obj.Name(), st, func(_ int, field *types.Var) (engine.Kind, error) {
		if !field.Exported() && field.Pkg() != obj.Pkg() {
			return engine.Void, fmt.Errorf("private field in imported type %v", t)
		}
		return engine.Void, nil
	})
	if err != nil {
		c.fail(pos, "%s", err)
	}
	return engine.DirectParam{Kind: engine.Structure, Pointer: pointer, Fields: fields}
}

func (c *compiler) directWrapper(pos token.Pos, obj types.Object, fn runtime.DirectFunc, origin engine.HostOrigin) {
	sig := obj.Type().(*types.Signature)
	if fn == nil || !directSignature(sig) {
		c.fail(pos, "invalid direct function %s", obj.Name())
	}
	m := &engine.BoundFunc{Invoke: fn}
	m.Origin = origin
	m.Params = make([]engine.DirectParam, sig.Params().Len())
	for i := range m.Params {
		typ := sig.Params().At(i).Type()
		switch types.Unalias(typ) {
		case reflectedType, constantType:
			m.Params[i].Kind = engine.InterfaceKind
		default:
			m.Params[i] = c.directParam(pos, obj, typ)
		}
	}
	if result, ok := singleResult(sig); ok {
		m.Result = c.directParam(pos, obj, result)
	}
	c.bindDirect(pos, obj, m)
}

func (c *compiler) bindDirect(pos token.Pos, obj types.Object, m engine.DirectInvoker) {
	b := c.newEmitter(c.funcs[obj])
	sig := obj.Type().(*types.Signature)
	if recv := sig.Recv(); recv != nil {
		b.addParam(pos, recv.Type())
	}
	b.wrapperSignature(pos, sig)
	dst := b.reserve(pos, len(b.f.Results))
	b.emit(pos, engine.OpDirectCall, dst, b.literal(pos, engine.Slot{X: m}), 0)
	b.finishWithResult(pos, dst)
}

type directKey struct {
	method  *types.Func
	pointer bool
}

func (c *compiler) directMethod(typ types.Type, method *types.Func) *engine.BoundMethod {
	if len(c.direct) == 0 {
		return nil
	}
	return c.direct[directKey{method, isPointer(typ)}]
}

// Both method expressions and interface calls can use a direct host
// binding. Promotion requires an adapter to select the embedded receiver.
func (c *compiler) methodBinding(sel *types.Selection, m *types.Func) (direct, promoted *engine.BoundMethod) {
	if len(sel.Index()) == 1 {
		return c.directMethod(sel.Recv(), m), nil
	}
	return nil, c.declaredBinding(m)
}

// Embedded selections and bodyless declarations use the exact receiver
// of the method, independently of the pointer depth of an outer selector.
func (c *compiler) declaredBinding(m *types.Func) *engine.BoundMethod {
	if recv := m.Signature().Recv(); recv != nil {
		return c.directMethod(recv.Type(), m)
	}
	return nil
}

func (c *compiler) collectMethods(hosts runtime.Bindings, packages map[string]runtime.SourcePackage) error {
	for name, value := range hosts {
		fn, ok := value.(runtime.DirectMethod)
		if !ok {
			continue
		}
		path, selector := hostabi.SplitMethod(name)
		if path == "" && strings.LastIndexByte(name, '.') <= 0 {
			return fmt.Errorf("invalid method binding %q", name)
		}
		if path == "" || packages[path] == nil || fn == nil {
			return fmt.Errorf("%q: expected a source package and a non-nil method binding", name)
		}
		if c.methodBinds == nil {
			c.methodBinds = make(map[string]map[string]runtime.DirectMethod)
		}
		if c.methodBinds[path] == nil {
			c.methodBinds[path] = make(map[string]runtime.DirectMethod)
		}
		c.methodBinds[path][selector] = fn
		delete(hosts, name)
	}
	return nil
}

func (c *compiler) bindMethods(pkg *types.Package) error {
	for selector, fn := range c.methodBinds[pkg.Path()] {
		name, method, _ := strings.Cut(selector, ".")
		recv, ptr := methodReceiver(pkg, name)
		if recv == nil || !token.IsExported(method) {
			return fmt.Errorf("%s: invalid method selector %q", pkg.Path(), selector)
		}
		var typ types.Type = recv
		if ptr {
			typ = types.NewPointer(typ)
		}
		// Select a declared method without implicitly taking an address.
		obj, index, _ := types.LookupFieldOrMethod(typ, false, pkg, method)
		m, ok := obj.(*types.Func)
		if !ok || len(index) != 1 || types.IsInterface(recv) {
			return fmt.Errorf("%s: unknown or promoted method %q", pkg.Path(), selector)
		}
		sig := m.Signature()
		if sig.Variadic() || !directSignature(sig) {
			return fmt.Errorf("unsupported direct method signature for %s", selector)
		}
		plan := &engine.BoundMethod{Invoke: fn}
		plan.Name, plan.Pointer = pkg.Path()+"."+selector, ptr
		var err error
		if st, ok := recv.Underlying().(*types.Struct); ok {
			plan.Receiver = engine.Structure
			plan.Fields, err = c.directFieldKinds(m.Pos(), selector, st, func(i int, field *types.Var) (engine.Kind, error) {
				if reflect.StructTag(st.Tag(i)).Get("ixgo2") == "handle" {
					if i != 0 || field.Exported() || field.Name() == "_" || !types.Identical(field.Type(), types.Universe.Lookup("any").Type()) {
						return engine.Void, fmt.Errorf("direct method %s requires a private any handle in field zero", selector)
					}
					return engine.AnyKind, nil
				}
				if !field.Exported() {
					return engine.Void, fmt.Errorf("direct method %s has a receiver with private fields", selector)
				}
				return engine.Void, nil
			})
			if err != nil {
				return err
			}
		} else {
			plan.Receiver = c.directKind(m.Pos(), selector, recv)
		}
		plan.Params = make([]engine.Kind, sig.Params().Len())
		for i := range plan.Params {
			plan.Params[i] = c.directKind(m.Pos(), selector, sig.Params().At(i).Type())
		}
		if result, ok := singleResult(sig); ok {
			plan.Result = c.directKind(m.Pos(), selector, result)
		}
		if c.direct == nil {
			c.direct = make(map[directKey]*engine.BoundMethod)
		}
		c.direct[directKey{m, ptr}] = plan
	}
	return nil
}

func factoryResult(sig *types.Signature, pkg *types.Package, native reflect.Type) *types.Struct {
	if sig.Params().Len() != 0 || sig.Results().Len() != 1 {
		return nil
	}
	p, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Pointer)
	if !ok {
		return nil
	}
	t, ok := types.Unalias(p.Elem()).(*types.Named)
	if !ok || t.Obj().Pkg() != pkg || t.Obj().Name() != native.Name() {
		return nil
	}
	st, _ := t.Underlying().(*types.Struct)
	return st
}

// Bind an external func() *T returning an exported function table. Reflection
// stops when the table is materialized. Calls use ordinary script closures.
func (c *compiler) compileFactory(pos token.Pos, obj types.Object, value any) error {
	table, err := engine.BindTable(overrideName(obj), value)
	if err != nil {
		return fmt.Errorf("%s: %w", c.p.Files.Position(pos), err)
	}
	native := table.Type
	sig := obj.Type().(*types.Signature)
	st := factoryResult(sig, obj.Pkg(), native)
	if st == nil || st.NumFields() == 0 || st.NumFields() != native.NumField() {
		return fmt.Errorf("%s: %s requires a non-nil function table factory matching %s", c.p.Files.Position(pos), obj.Name(), sig)
	}
	names := adapterNames()
	table.Fields = make([]engine.FactoryField, st.NumFields())
	for i := range table.Fields {
		f, g := native.Field(i), st.Field(i)
		typ, sig := names.factorySignature(f.Type, g.Type(), obj.Pkg(), native.PkgPath())
		if typ == nil || !f.IsExported() || f.Anonymous || g.Anonymous() || f.Name != g.Name() || string(f.Tag) != st.Tag(i) {
			return fmt.Errorf("%s: %s requires a matching exported function field with a direct adapter for %s.%s",
				c.p.Files.Position(pos), obj.Name(), native.Name(), g.Name())
		}
		table.Fields[i] = engine.FactoryField{Type: typ, Fn: c.factoryWrapper(pos, native.Name()+"."+f.Name, sig)}
	}
	c.bindDirect(pos, obj, table)
	return nil
}

func (m importedNames) factorySignature(t reflect.Type, typ types.Type, pkg *types.Package, path string) (reflect.Type, *types.Signature) {
	var name string
	if named, ok := types.Unalias(typ).(*types.Named); ok {
		if named.Obj().Pkg() != pkg {
			return nil, nil
		}
		name = named.Obj().Name()
	}
	t = engine.TableFieldType(t, name, path)
	sig, _ := typ.Underlying().(*types.Signature)
	if t == nil || sig == nil || !types.Identical(m.signature(t, nil), sig) {
		return nil, nil
	}
	return t, sig
}

// Host and library function results use the same captured adapter as a
// function table field. Nil results have no environment or wrapper value.
func (b *emitter) wrapFunctionResults(pos token.Pos, dst engine.Reg, sig *types.Signature) {
	if sig == nil {
		return
	}
	for j := range sig.Results().Len() {
		nested, ok := sig.Results().At(j).Type().(*types.Signature)
		if !ok {
			continue
		}
		fn := b.factoryWrapper(pos, "<host.result>", nested)
		b.captureCallable(pos, fn, dst+engine.Reg(j))
	}
}

func (b *emitter) captureCallable(pos token.Pos, fn *engine.Function, src engine.Reg) {
	for _, in := range fn.CaptureCallable(b.pc(), src, b.alloc(pos)) {
		b.emit(pos, in.Op, in.D, in.A, in.B)
	}
}

func (c *compiler) factoryWrapper(pos token.Pos, name string, sig *types.Signature) *engine.Function {
	_, b := c.methodFrame(pos, name, sig, nil)
	b.f.SignatureID = c.typeID(sig)
	b.f.TableBody(pos)
	return b.f
}

func (b *emitter) boundCall(pos token.Pos, dst engine.Reg, record engine.HostCall, h declaredHost) engine.Reg {
	plan := engine.HostCallPlan{HostCall: record}
	plan.Origin = h.Origin
	plan.Origin.Signature = h.CallSignature()
	call := plan.Bind(h.Host)
	if h.Origin.Private && h.signature != nil {
		sig := h.signature
		plan.In, plan.Out = sig.Params().Len(), sig.Results().Len()
	}
	b.emitHostCall(pos, dst, plan, call)
	b.wrapFunctionResults(pos, dst, h.signature)
	return dst
}

// The instruction addresses a plan and its executable adapter by one index.
func (b *emitter) emitHostCall(pos token.Pos, dst engine.Reg, plan engine.HostCallPlan, call engine.NativeCall) engine.Reg {
	b.emit(pos, vm.Host, dst, engine.Reg(len(b.f.Calls)), 0)
	b.f.CallPlans = append(b.f.CallPlans, plan)
	b.f.Calls = append(b.f.Calls, call)
	return dst
}

// Key by binding name so aliased addresses can be rebound independently.
func (b *emitter) hostAddress(pos token.Pos, h declaredHost) engine.Reg {
	r := b.keyedLiteral(pos, engine.Slot{X: h.Origin}, engine.Literal{Val: engine.Slot{X: h.address}})
	b.f.RecordAddress(r, h.Origin)
	return r
}

// Keep only the identities usable at the host boundary. Parameter names and
// aliases are irrelevant, but named parameter types are part of a signature.
func (c *compiler) registerCallback(sig *types.Signature) int {
	id := c.typeID(sig)
	// typeID has already interned identical types, including aliases.
	// Write their potentially nested string keys only once per compilation.
	if id >= len(c.callbacks) {
		c.callbacks = slices.Grow(c.callbacks, id+1-len(c.callbacks))[:id+1]
	} else if c.callbacks[id] {
		return id
	}
	c.callbacks[id] = true
	key := typekey.Of(sig)
	if c.p.CallbackIDs == nil {
		c.p.CallbackIDs = make(map[string]int)
	} else if c.p.CallbackIDs[key] != 0 {
		return id
	}
	c.p.CallbackIDs[key] = id
	// A Go adapter may itself take callbacks. Descend only into anonymous
	// types, so recursive named declarations cannot create cycles.
	for p := range sig.Params().Variables() {
		if nested, ok := types.Unalias(p.Type()).(*types.Signature); ok {
			c.registerCallback(nested)
		}
	}
	return id
}

func (c *compiler) methodCallback(pos token.Pos, name string) *engine.Function {
	sig := types.NewSignatureType(nil, nil, nil, nil, nil, false)
	method := types.NewFunc(pos, nil, name, sig)
	_, child := c.methodFrame(pos, name, sig, nil)
	recv := child.captureReceiver(pos, 0, engine.AnyKind)
	child.returnCall(pos, engine.OpIndirect, child.resolveMethod(pos, method, recv, false), recv)
	return child.f
}

// A native map can pass through any only if both declared types match.
func nativeMapKind(m *types.Map) engine.Kind {
	key, elem := types.Unalias(m.Key()), types.Unalias(m.Elem())
	if key != key.Underlying() || elem != elem.Underlying() {
		return engine.Void
	}
	value := scalarKind(elem)
	if iface, ok := elem.(*types.Interface); ok && iface.Empty() {
		value = engine.AnyKind
	}
	k := scalarKind(key)<<8 | value
	if !k.ScalarMap() {
		return engine.Void
	}
	return k
}
