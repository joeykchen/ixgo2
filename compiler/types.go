package compiler

import (
	"fmt"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/methodset"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/runtime"
)

func (c *compiler) collectSymbols(root *types.Package, libs libraries, sources []*types.Package) {
	s := c.p.Symbols
	if s != nil {
		if name := root.Name(); libs[name] == nil {
			s.Aliases[name] = ""
		}
		c.collectPackage(root, "", "")
	}
	// A path outranks a short name. Ambiguity belongs to the package
	// name, even when just one of the packages declares the member.
	counts := map[string]int{root.Name(): 1}
	for _, pkg := range sources {
		counts[pkg.Name()]++
	}
	for _, pkg := range sources {
		prefix, short := pkg.Path()+".", ""
		if n := pkg.Name(); counts[n] == 1 && libs[n] == nil {
			if s != nil {
				s.Aliases[n] = prefix
			} else {
				short = n + "."
			}
		}
		c.collectPackage(pkg, prefix, short)
	}
}

func (c *compiler) collectPackage(pkg *types.Package, prefix, short string) {
	s := c.p.Symbols
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if !obj.Pos().IsValid() || s == nil && !obj.Exported() {
			continue
		}
		key := prefix + name
		// The REPL always binds exported functions. With full metadata
		// the shared alias table already handles short names.
		if id, ok := c.funcs[obj]; ok && prefix != "" {
			c.p.Names[key] = id
			if short != "" {
				c.p.Names[short+name] = id
			}
		}
		if s == nil {
			continue
		}
		sym := runtime.Symbol{Name: name, PackagePath: typekey.Path(pkg)}
		switch obj := obj.(type) {
		case *types.Const:
			sym.Kind = token.CONST
			s.Constants[key] = obj.Val()
		case *types.TypeName:
			sym.Kind = token.TYPE
			if t, ok := c.receiverType(obj); ok {
				s.Types[key] = t
			}
		case *types.Func:
			sym.Kind = token.FUNC
		case *types.Var:
			sym.Kind = token.VAR
			if id, ok := c.globals[obj]; ok && prefix != "" {
				c.publishGlobal(key, obj, id, c.kind(obj.Type(), obj.Pos()))
			}
		default:
			continue
		}
		s.Declarations[key] = sym
	}
}

// Receiver layouts may use a named scalar's underlying type. Native
// record fields must themselves be basic after resolving aliases.
func bindingScalar(t types.Type) bool {
	b, ok := t.(*types.Basic)
	return ok && b.Kind() != types.UnsafePointer
}

// Accept scalars and records of scalars or empty markers. Aliases may name
// instantiated types, but a declaration with open parameters has no layout.
func (c *compiler) receiverType(obj *types.TypeName) (engine.ReceiverType, bool) {
	if g, ok := obj.Type().(interface{ TypeParams() *types.TypeParamList }); ok && g.TypeParams().Len() != 0 {
		return engine.ReceiverType{}, false
	}
	t := types.Unalias(obj.Type())
	underlying := t.Underlying()
	var h engine.ReceiverType
	if st, ok := underlying.(*types.Struct); ok {
		h.Fields = make([]engine.Kind, st.NumFields())
		for j := range h.Fields {
			f := st.Field(j)
			if !f.Exported() && f.Pkg() != obj.Pkg() {
				return engine.ReceiverType{}, false
			}
			field := f.Type().Underlying()
			switch {
			case bindingScalar(field):
				h.Fields[j] = c.directKind(obj.Pos(), obj.Name(), f.Type())
			case isEmptyStruct(field):
				h.Fields[j] = engine.EmptyRecord
			default:
				return engine.ReceiverType{}, false
			}
		}
	} else if !bindingScalar(underlying) {
		return engine.ReceiverType{}, false
	}
	h.View = c.reflectView(t)
	if n, ok := t.(*types.Named); ok && n.Obj().Pkg() == obj.Pkg() {
		h.Direct = c.descriptor(obj.Pos(), t)
		h.Ptr = c.descriptor(obj.Pos(), types.NewPointer(t))
	}
	return h, true
}

// Method names are indexed separately. Ignore parameter names, and qualify
// types by package path so two packages with the same name stay distinct.
func methodIdentity(pkg *types.Package, recv types.Type, sig *types.Signature) string {
	var key typekey.Writer
	key.WriteString(typekey.Path(pkg))
	key.WriteByte(' ')
	key.Add(recv)
	key.Add(sig)
	return key.String()
}

type elementType interface{ Elem() types.Type }

// FindMethod binds an exported method using an equivalent Go declaration.
func FindMethod(i *runtime.Instance, receiver any, method *types.Func) (runtime.Value, error) {
	if method != nil && method.Pkg() != nil {
		if sig := method.Signature(); sig.Recv() != nil && sig.TypeParams().Len() == 0 {
			return engine.BindDeclaredMethod(i, receiver, method.Name(), methodIdentity(method.Pkg(), sig.Recv().Type(), sig))
		}
	}
	return runtime.Value{}, fmt.Errorf("expected a concrete method declaration")
}

func (b *emitter) addResult(pos token.Pos, t types.Type) {
	k := b.kind(t, pos)
	if scalar := b.scalarBinding(t, k); scalar != nil {
		b.p.Exports.Results[engine.ResultSite{Fn: b.f, Index: len(b.f.Results)}] = scalar
	}
	b.f.Results = append(b.f.Results, k)
}

// Ordinary record parameters and results still require script storage.
// Only an interface box carries both the descriptor and the field data.
func (c *compiler) scalarBinding(t types.Type, k engine.Kind) *engine.NativeBinding {
	if !k.IsScalar() {
		return nil
	}
	return c.boxBinding(t, k)
}

func (c *compiler) boxBinding(t types.Type, k engine.Kind) *engine.NativeBinding {
	if c.bindingCache == nil {
		return nil
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.TypeParams().Len() != 0 {
		return nil
	}
	obj := n.Obj()
	underlying := n.Underlying()
	if obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return nil
	}
	if cached, ok := c.bindingCache[obj]; ok {
		return cached
	}
	path := typekey.Path(obj.Pkg())
	key := path + "." + obj.Name()
	w := c.BindingTypes.Values[key]
	var fields []reflect.StructField
	st, record := underlying.(*types.Struct)
	switch {
	case w != nil && (!record || k != engine.Structure):
		c.fail(obj.Pos(), "expected record for %s", key)
	case w != nil && !w.Record:
		if st.NumFields() != 1 || st.Field(0).Name() != "native" || st.Field(0).Embedded() || !types.Identical(st.Field(0).Type(), types.Universe.Lookup("any").Type()) {
			c.fail(obj.Pos(), "invalid wrapped type %s", key)
		}
	case record:
		if k != engine.Structure || w == nil && n.NumMethods() != 0 && c.Named[key] == nil {
			return nil
		}
		fields = make([]reflect.StructField, st.NumFields())
		for j := range fields {
			f := st.Field(j)
			basic := types.Unalias(f.Type())
			if w != nil {
				basic = basic.Underlying()
			}
			if !f.Exported() || f.Embedded() || !bindingScalar(basic) {
				if w != nil {
					c.fail(f.Pos(), "invalid value field %s.%s", key, f.Name())
				}
				return nil
			}
			fields[j] = engine.NativeField(f.Name(), reflect.StructTag(st.Tag(j)), c.kind(basic, f.Pos()))
		}
	case !bindingScalar(underlying):
		return nil
	}
	var bound *engine.NativeBinding
	if w != nil {
		if w.Record && !w.Matches(fields) {
			c.fail(obj.Pos(), "invalid value layout %s", key)
		}
		bound = &engine.NativeBinding{Typ: w.Type, Adapter: w}
	} else if typ, err := c.BindingTypes.Resolve(path, obj.Name(), k.NativeType(), fields); err != nil {
		c.fail(obj.Pos(), "%v", err)
	} else if typ != nil {
		bound = &engine.NativeBinding{Typ: typ}
		if k != engine.Structure {
			c.inputs.scalars = append(c.inputs.scalars, obj)
		}
	}
	if bound != nil && c.p.Exports == nil {
		c.p.Exports = engine.NewNativeExports()
	}
	c.bindingCache[obj] = bound
	return bound
}

// An interface value may arrive directly from the host without a concrete
// boxing instruction in the script. Only consider explicitly bound values
// in checked packages. Keep the order stable because descriptors allocate IDs.
func (c *compiler) addValueInputs(root *types.Package, libs libraries) {
	for _, key := range hostabi.SortedNames(c.Values) {
		at := strings.LastIndexByte(key, '.')
		if at < 1 {
			continue
		}
		pkg := libs[key[:at]]
		if pkg == nil && key[:at] == typekey.Path(root) {
			pkg = root
		}
		if pkg == nil {
			continue
		}
		obj, _ := pkg.Scope().Lookup(key[at+1:]).(*types.TypeName)
		if obj == nil || obj.IsAlias() {
			continue
		}
		if t, ok := obj.Type().(*types.Named); ok && t.TypeParams().Len() == 0 {
			c.inputs.addReceiver(t)
		}
	}
}

// Only reflection, host symbol lookup and later REPL steps can discover
// methods not named by a reachable interface call or assertion.
type dynamicInputs struct {
	full      bool
	scalars   []*types.TypeName
	receivers []methodset.Receiver
	methods   []*types.Func
	seen      map[engine.MethodKey]bool
}

func (d *dynamicInputs) addReceiver(typ types.Type) bool {
	r, ok := methodset.For(typ)
	if ok {
		d.receivers = append(d.receivers, r)
	}
	return ok
}

// A selected method may box a new type or reveal another interface call.
// Pair each new use with previous receivers and vice versa, in discovery
// order so descriptor and function IDs remain reproducible.
func (c *compiler) bindInputs(root *types.Package, libs libraries) {
	d := &c.inputs
	var scalar, checked, used int
	for scalar < len(d.scalars) || checked < len(d.receivers) || used < len(d.methods) {
		for ; scalar < len(d.scalars); scalar++ {
			obj := d.scalars[scalar]
			c.descriptor(obj.Pos(), obj.Type())
		}
		if used == 0 && len(d.methods) > 0 && len(c.Values) > 0 {
			c.addValueInputs(root, libs)
		}
		methods, receivers := d.methods, d.receivers
		for _, m := range methods[:used] {
			c.bindMethodSets(m, receivers[checked:])
		}
		for _, m := range methods[used:] {
			c.bindMethodSets(m, receivers)
		}
		used, checked = len(methods), len(receivers)
		c.compilePending()
	}
}

func (c *compiler) bindMethodSets(m *types.Func, receivers []methodset.Receiver) {
	for i := range receivers {
		s, ok := receivers[i].Lookup(m, len(c.inputs.methods))
		if !ok || !types.Identical(s.Obj().Type(), m.Type()) || methodset.Generic(&s) {
			continue
		}
		pos := s.Obj().Pos()
		t := c.describeType(pos, s.Recv(), c.inputs.full)
		c.describeMethod(pos, &s, t)
	}
}

func (c *compiler) interfaceMethod(m *types.Func) engine.MethodKey {
	key := c.methodKey(m)
	d := &c.inputs
	if (!d.full || len(c.Values) > 0) && !d.seen[key] {
		if d.seen == nil {
			d.seen = make(map[engine.MethodKey]bool)
		}
		d.seen[key] = true
		d.methods = append(d.methods, m)
	}
	return key
}

func (c *compiler) methodKey(m *types.Func) engine.MethodKey {
	return engine.MethodKey{ID: m.Id(), Signature: c.typeID(m.Type())}
}

// A native value already preserves its Go identity. Script-only types
// need their own descriptor for concrete identity and method sets.
func (c *compiler) descriptor(pos token.Pos, typ types.Type) *engine.DynamicType {
	return c.describeType(pos, typ, true)
}

// A value found only through a host interface needs neither an implicit
// pointer type nor the rest of its methods. Reflection, symbol lookup and
// REPL calls can discover other methods, so retain the complete type there.
func (c *compiler) describeType(pos token.Pos, typ types.Type, full bool) *engine.DynamicType {
	id := c.typeID(typ)
	if t := c.dynamic[id]; t != nil {
		return t
	}
	if c.dynamic == nil {
		c.dynamic = make(map[int]*engine.DynamicType)
	}
	k := c.kind(typ, pos)
	underlying := typ.Underlying()
	t := &engine.DynamicType{ID: id, Name: c.descriptorName(typ), Kind: k}
	// Publish the descriptor before following recursive fields and signatures.
	c.dynamic[id] = t
	if binding := c.boxBinding(typ, k); binding != nil {
		c.p.Exports.Boxes[t] = binding
		if old := c.p.Exports.Native[binding.Typ]; old != nil && old != t {
			c.fail(pos, "ambiguous type binding for %v", binding.Typ)
		}
		c.p.Exports.Native[binding.Typ] = t
	}
	switch u := typ.(type) {
	case *types.Basic:
		t.Native = k != engine.OpaqueKind
	case *types.Array, *types.Slice:
		// A named element needs script identity even with scalar storage.
		_, named := types.Unalias(u.(elementType).Elem()).(*types.Named)
		t.Native = !named && !k.ScriptContainer()
	case *types.Pointer:
		t.Pointer = hostPointerElem(u)
	case *types.Map:
		t.Native = nativeMapKind(u) != engine.Void
	case *types.Chan:
		// Only unnamed channels can use their native handle as the
		// dynamic value. Defined channels keep their type and methods.
		t.Native = !k.ScriptChannel()
	default:
		t.Native = k == engine.AnyKind
	}
	if c.localTypes != nil {
		t.ReflectInfo = &engine.ReflectInfo{View: c.reflectView(typ)}
		if c.p.Reflected == nil {
			c.p.Reflected = make(map[runtime.Type]*engine.DynamicType)
		}
		c.p.Reflected[t.View] = t
		// Constructors return an unnamed type even when the program
		// only refers to a defined array, map or struct.
		if c.reflection.composite && t.View.Name() != "" && (k.IsArray() || k.IsMap() || k == engine.Structure) {
			c.descriptor(pos, typ.Underlying())
		}
		c.reflectCollection(pos, typ, t)
		if ptr, ok := underlying.(*types.Pointer); ok {
			// Formatting a pointer to a record also needs its field types.
			_, record := ptr.Elem().Underlying().(*types.Struct)
			if c.reflection.address || c.reflection.field && record {
				t.Elem = c.descriptor(pos, types.Unalias(ptr.Elem()))
			}
		} else if full && c.reflection.address && !k.IsInterface() && k != engine.ReflectValueKind {
			c.descriptor(pos, types.NewPointer(typ))
		}
		if k == engine.Callable {
			c.reflectSignature(pos, underlying.(*types.Signature), t)
		}
	}
	if t.Native {
		return t
	}
	t.Shape = c.aggregateShape(pos, typ, k)
	if k == engine.Structure && c.reflection.field {
		st := underlying.(*types.Struct)
		t.Fields = slices.Grow(t.Fields, st.NumFields())
		for field := range st.Fields() {
			t.Fields = append(t.Fields, c.descriptor(pos, types.Unalias(field.Type())))
		}
	}
	if types.Comparable(typ) && !k.IsInterface() {
		t.KeyFields = c.keyFields(pos, typ, k)
		t.Key = k.BindKey(t.KeyFields)
	}
	if iface, ok := underlying.(*types.Interface); ok {
		t.NativeCheck = assertionFor(iface)
		if full {
			c.describeInterfaceMethods(pos, iface, t)
		}
	} else if full {
		c.describeConcreteMethods(pos, typ, t)
	}
	return t
}

func (c *compiler) describeConcreteMethods(pos token.Pos, typ types.Type, t *engine.DynamicType) {
	if !c.inputs.full {
		if c.inputs.addReceiver(typ) {
			// NativeValue needs the marker even if no method is called.
			t.Methods = make(map[engine.MethodKey]engine.MethodImpl)
		}
		return
	}
	set := types.NewMethodSet(typ)
	for s := range set.Methods() {
		if methodset.Generic(s) {
			continue
		}
		if t.Methods == nil {
			t.Methods = make(map[engine.MethodKey]engine.MethodImpl, set.Len())
		}
		c.describeMethod(pos, s, t)
	}
}

func (c *compiler) describeInterfaceMethods(pos token.Pos, iface *types.Interface, t *engine.DynamicType) {
	methods := make([]*types.Func, 0, iface.NumMethods())
	var hasPrivate bool
	for m := range iface.Methods() {
		if m.Signature().TypeParams().Len() != 0 {
			continue
		}
		methods = append(methods, m)
		hasPrivate = hasPrivate || !m.Exported()
	}
	if len(methods) == 0 {
		return
	}
	// Interface.Method can put exported names first and group private methods
	// by name. Preserve MethodSet's package-qualified ID order for dispatch.
	if hasPrivate {
		slices.SortFunc(methods, func(a, b *types.Func) int { return strings.Compare(a.Id(), b.Id()) })
	}
	t.Methods = make(map[engine.MethodKey]engine.MethodImpl, len(methods))
	if c.reflection.methods {
		t.Listed = make([]engine.ReflectedMethod, len(methods))
	}
	for i, m := range methods {
		t.Methods[c.interfaceMethod(m)] = engine.MethodImpl{}
		if c.reflection.methods {
			method := engine.ReflectedMethod{Name: m.Name(), Abstract: c.descriptor(pos, m.Signature()).View}
			if !m.Exported() && m.Pkg() != nil {
				method.Path = typekey.Path(m.Pkg())
			}
			t.Listed[i] = method
		}
	}
	// Reflection uses Go display order after IDs have been assigned.
	if hasPrivate && c.reflection.methods {
		slices.SortFunc(t.Listed, engine.CompareReflectedMethods)
	}
}

func (c *compiler) describeMethod(pos token.Pos, s *types.Selection, t *engine.DynamicType) {
	m := s.Obj().(*types.Func)
	key := c.methodKey(m)
	if t.Methods == nil {
		t.Methods = make(map[engine.MethodKey]engine.MethodImpl)
	} else if t.Methods[key].Body != nil {
		return
	}
	typ := s.Recv()
	id := c.methodTarget(s, m, nil)
	direct, promoted := c.methodBinding(s, m)
	entry := engine.MethodImpl{Body: &engine.Closure{Fn: c.p.Funcs[id]}, Direct: direct}
	if promoted != nil {
		// Reflection and BindMethod share the promoted call target.
		// Saved interface methods still use the script body.
		id = c.methodTarget(s, m, promoted)
		entry.Promoted = &engine.Closure{Fn: c.p.Funcs[id]}
	}
	t.Methods[key] = entry
	if c.step.declares(m) && !c.replType(typ).fromInput {
		c.step.types.methods = append(c.step.types.methods, stepMethod{t, key})
	}
	if m.Exported() && (c.p.Symbols != nil || c.reflection.methods) {
		if t.ReflectInfo == nil {
			t.ReflectInfo = &engine.ReflectInfo{}
		}
		t.Listed = append(t.Listed, c.reflectMethod(pos, s, id))
	}
}

func assertionFor(iface *types.Interface) *engine.NativeAssertion {
	if types.Implements(types.Universe.Lookup("error").Type(), iface) {
		return &engine.ErrorAssertion
	}
	if types.Implements(standard["runtime"]["runtime.Error"].(libraryType).typ, iface) {
		return &engine.RuntimeErrorAssertion
	}
	if s := streamInterface(iface); s != nil {
		return &s.NativeAssertion
	}
	constants := types.Implements(constantType, iface)
	reflected := types.Implements(reflectedType, iface)
	switch {
	case constants && reflected:
		return &engine.StringerAssertion
	case constants:
		return &engine.ConstantAssertion
	case reflected:
		return &engine.TypeAssertion
	}
	return nil
}

// Function-local types carry their enclosing instantiation. An argument
// also needs its declaration ordinal to distinguish two shadowed names.
type localType struct {
	outer   []types.Type
	ordinal int
}

// Missing-method errors use compact braces only for the outer interface.
func (c *compiler) descriptorName(typ types.Type) string {
	if i, ok := types.Unalias(typ).(*types.Interface); ok {
		return interfaceName(i, true, c.displayName)
	}
	return c.displayName(typ)
}

func (c *compiler) displayName(typ types.Type) string {
	return c.typeName(typ, false)
}

// An interned type has one spelling regardless of which alias was seen first.
// Keep package paths throughout concrete type arguments.
func (c *compiler) typeName(typ types.Type, argument bool) string {
	name := func(t types.Type) string { return c.typeName(t, argument) }
	switch t := types.Unalias(typ).(type) {
	case *types.Basic:
		return types.Typ[t.Kind()].String()
	case *types.Named:
		return c.namedTypeName(t, argument)
	case *types.Pointer:
		return "*" + name(t.Elem())
	case *types.Slice:
		return "[]" + name(t.Elem())
	case *types.Array:
		return "[" + strconv.FormatInt(t.Len(), 10) + "]" + name(t.Elem())
	case *types.Map:
		return "map[" + name(t.Key()) + "]" + name(t.Elem())
	case *types.Chan:
		elem := name(t.Elem())
		if t.Dir() == types.SendRecv && strings.HasPrefix(elem, "<-chan ") {
			elem = "(" + elem + ")"
		}
		return engine.ChannelDirs[t.Dir()].String() + " " + elem
	case *types.Signature:
		return "func" + signatureName(t, name)
	case *types.Interface:
		return interfaceName(t, false, name)
	case *types.Struct:
		return typeMembers("struct", t.NumFields(), false, func(i int) string {
			// An embedded alias still supplies the field identifier.
			f := t.Field(i)
			field := f.Name() + " " + name(f.Type())
			if tag := t.Tag(i); tag != "" {
				field += " " + strconv.Quote(tag)
			}
			return field
		})
	}
	return types.TypeString(typ, typekey.Path)
}

func (c *compiler) namedTypeName(n *types.Named, argument bool) string {
	obj := n.Obj()
	if obj.Pkg() == nil {
		return obj.Name()
	}
	local := c.localTypes[obj]
	qualifier := obj.Pkg().Name()
	if argument {
		qualifier = typekey.Path(obj.Pkg())
	}
	name := qualifier + "." + obj.Name()
	outer, args := len(local.outer), n.TypeArgs()
	if count := outer + args.Len(); count > 0 {
		names := make([]string, count)
		for i, arg := range local.outer {
			names[i] = c.typeName(arg, true)
		}
		for i := range args.Len() {
			names[outer+i] = c.typeName(args.At(i), true)
		}
		sep := ""
		if outer > 0 && args.Len() > 0 {
			sep = ";"
		}
		name += "[" + strings.Join(names[:outer], ",") + sep + strings.Join(names[outer:], ",") + "]"
	}
	if argument && local.ordinal > 0 {
		name += "·" + strconv.Itoa(local.ordinal)
	}
	return name
}

func signatureName(sig *types.Signature, name func(types.Type) string) string {
	tuple := func(items *types.Tuple, variadic bool) string {
		names := make([]string, items.Len())
		for i := range names {
			typ := items.At(i).Type()
			if variadic && i == len(names)-1 {
				names[i] = "..." + name(typ.Underlying().(*types.Slice).Elem())
			} else {
				names[i] = name(typ)
			}
		}
		return strings.Join(names, ", ")
	}
	params := "(" + tuple(sig.Params(), sig.Variadic()) + ")"
	switch results := sig.Results(); results.Len() {
	case 0:
		return params
	case 1:
		return params + " " + name(results.At(0).Type())
	default:
		return params + " (" + tuple(results, false) + ")"
	}
}

func interfaceName(t *types.Interface, compact bool, name func(types.Type) string) string {
	return typeMembers("interface", t.NumMethods(), compact, func(i int) string {
		m := t.Method(i)
		return m.Name() + signatureName(m.Signature(), name)
	})
}

func typeMembers(kind string, count int, compact bool, member func(int) string) string {
	if count == 0 {
		return kind + " {}"
	}
	open, end := " { ", " }"
	if compact {
		open, end = "{", "}"
	}
	var b strings.Builder
	b.WriteString(kind + open)
	for i := range count {
		if i != 0 {
			b.WriteString("; ")
		}
		b.WriteString(member(i))
	}
	b.WriteString(end)
	return b.String()
}

// Intern the reflected identity independently of the concrete storage kind.
// In particular, T and the element of *T must refer to the same descriptor.
func (c *compiler) reflectView(t types.Type) runtime.Type {
	t = types.Unalias(t)
	switch u := t.(type) {
	case *types.Basic:
		if u.Kind() != types.UnsafePointer {
			return c.kind(u, 0).NativeType()
		}
	case *types.Interface:
		if u.Empty() {
			return reflect.TypeFor[any]()
		}
	case *types.Slice:
		return engine.SliceViewOf(c.reflectView(u.Elem()))
	case *types.Pointer:
		return engine.PointerViewOf(c.reflectView(u.Elem()))
	case *types.Chan:
		if native := c.channelKind(u, 0).NativeType(); native != nil {
			return native
		}
	case *types.Map:
		if native := nativeMapKind(u).NativeType(); native != nil {
			return native
		}
	case *types.Array:
		if elem, ok := c.reflectView(u.Elem()).(reflect.Type); ok {
			return reflect.ArrayOf(int(u.Len()), elem)
		}
	}
	return c.scriptView(t)
}

// Register the view before walking fields and elements that can refer to it.
func (c *compiler) scriptView(t types.Type) runtime.Type {
	id := c.typeID(t)
	if v := c.views[id]; v != nil {
		return v
	}
	// A reflect.Type saved by a previous Eval remains a valid lookup key.
	if c.step != nil {
		if v := c.step.types.session.boxed[id]; v != nil {
			return v
		}
	}
	if c.views == nil {
		c.views = make(map[int]runtime.Type)
	}
	v := &reflectx.ScriptType{Display: c.displayName(t), IsComparable: types.Comparable(t)}
	if t == types.Typ[types.UnsafePointer] {
		v.Path, v.TypeName = "unsafe", "Pointer"
	} else if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil {
		v.Path = typekey.Path(named.Obj().Pkg())
		v.TypeName = strings.TrimPrefix(v.Display, named.Obj().Pkg().Name()+".")
	}
	c.views[id] = v
	u := t.Underlying()
	switch x := u.(type) {
	case *types.Basic:
		v.ReflectKind = reflect.UnsafePointer
		if x.Kind() != types.UnsafePointer {
			v.ReflectKind = c.kind(x, 0).NativeType().Kind()
		}
	case *types.Array:
		v.ReflectKind = reflect.Array
	case *types.Slice:
		v.ReflectKind = reflect.Slice
	case *types.Pointer:
		v.ReflectKind = reflect.Pointer
	case *types.Struct:
		v.ReflectKind = reflect.Struct
		v.Fields = c.reflectFields(x)
	case *types.Interface:
		v.ReflectKind = reflect.Interface
	case *types.Signature:
		v.ReflectKind = reflect.Func
	case *types.Map:
		v.ReflectKind = reflect.Map
	case *types.Chan:
		v.ReflectKind = reflect.Chan
	}
	if elem, ok := u.(elementType); ok {
		v.Elem = c.reflectView(elem.Elem())
	}
	return v
}
