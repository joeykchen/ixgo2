package compiler

import (
	"fmt"
	"go/ast"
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
		sym := runtime.Symbol{Name: name, PackagePath: packagePath(pkg)}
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
	var key signatureKey
	key.WriteString(packagePath(pkg))
	key.WriteByte(' ')
	key.add(recv)
	key.add(sig)
	return key.String()
}

type elementType interface{ Elem() types.Type }

// Recurse through host parameter types. A spelling such as []Alias
// must compare equal to []int even across separate type checkers.
type signatureKey struct {
	hostabi.SignatureWriter
	qualify func(*signatureKey, *types.TypeName)
}

func (key *signatureKey) add(typ types.Type) {
	switch t := types.Unalias(typ).(type) {
	case *types.Basic:
		key.WriteString(types.Typ[t.Kind()].Name())
	case *types.Named:
		obj := t.Obj()
		if pkg := obj.Pkg(); pkg != nil {
			if key.qualify != nil {
				key.qualify(key, obj)
			} else {
				key.WriteString(packagePath(pkg))
			}
			key.WriteByte('.')
		}
		key.WriteString(obj.Name())
		if args := t.TypeArgs(); args.Len() > 0 {
			key.WriteByte('[')
			for arg := range args.Types() {
				key.add(arg)
				key.WriteByte(',')
			}
			key.WriteByte(']')
		}
	case *types.Signature:
		in, out := t.Params(), t.Results()
		key.Function(t.Variadic(), in.Len(), out.Len(),
			func(i int) { key.add(in.At(i).Type()) },
			func(i int) { key.add(out.At(i).Type()) })
	case elementType:
		// Every container key ends with the recursively normalized element.
		switch u := t.(type) {
		case *types.Map:
			key.WriteString("map[")
			key.add(u.Key())
			key.WriteByte(']')
		case *types.Pointer:
			key.WriteByte('*')
		case *types.Slice:
			key.WriteString("[]")
		case *types.Array:
			key.Array(u.Len())
		case *types.Chan:
			key.Channel(int(u.Dir()))
		}
		key.add(t.Elem())
	case *types.Struct:
		key.WriteString("struct{")
		for i := range t.NumFields() {
			f := t.Field(i)
			fmt.Fprintf(key, "%q%t%q", f.Id(), f.Embedded(), t.Tag(i))
			key.add(f.Type())
			key.WriteByte(';')
		}
		key.WriteByte('}')
	case *types.Interface:
		key.WriteString("interface{")
		for m := range t.Methods() {
			key.WriteString(strconv.Quote(m.Id()))
			key.add(m.Type())
			key.WriteByte(';')
		}
		key.WriteByte('}')
	default:
		key.WriteString(types.TypeString(t, packagePath))
	}
}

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
	path := packagePath(obj.Pkg())
	var fields []reflect.StructField
	if st, ok := underlying.(*types.Struct); ok {
		if k != engine.Structure || n.NumMethods() != 0 && c.Named[path+"."+obj.Name()] == nil {
			return nil
		}
		fields = make([]reflect.StructField, st.NumFields())
		for j := range fields {
			f := st.Field(j)
			basic := types.Unalias(f.Type())
			if !f.Exported() || f.Embedded() || !bindingScalar(basic) {
				return nil
			}
			fields[j] = engine.NativeField(f.Name(), reflect.StructTag(st.Tag(j)), c.kind(basic, f.Pos()))
		}
	} else if !bindingScalar(underlying) {
		return nil
	}
	typ, err := c.BindingTypes.Resolve(path, obj.Name(), k.NativeType(), fields)
	if err != nil {
		c.fail(obj.Pos(), "%v", err)
	}
	var bound *engine.NativeBinding
	if typ != nil {
		bound = &engine.NativeBinding{Typ: typ}
		if k != engine.Structure {
			c.scalarInputs = append(c.scalarInputs, n)
		}
	}
	c.bindingCache[obj] = bound
	return bound
}

func (c *compiler) methodKey(m *types.Func) engine.MethodKey {
	return engine.MethodKey{ID: m.Id(), Signature: c.typeID(m.Type())}
}

// A native value already preserves its Go identity. Script-only types
// need their own descriptor for concrete identity and method sets.
func (c *compiler) descriptor(pos token.Pos, typ types.Type) *engine.DynamicType {
	id := c.typeID(typ)
	if t := c.dynamic[id]; t != nil {
		return t
	}
	if c.dynamic == nil {
		c.dynamic = make(map[int]*engine.DynamicType)
	}
	k := c.kind(typ, pos)
	underlying := typ.Underlying()
	t := &engine.DynamicType{ID: id, Name: runtimeTypeName(typ), Kind: k}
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
		if ptr := c.hostPointerType(u); ptr != nil {
			// A typed nil has a native representation but no script address to expose.
			t.NilPointer = reflect.Zero(ptr).Interface()
		}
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
		} else if c.reflection.address && !k.IsInterface() && k != engine.ReflectValueKind {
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
	if iface, ok := typ.Underlying().(*types.Interface); ok {
		t.NativeCheck = assertionFor(iface)
	}
	c.describeMethods(pos, typ, t)
	return t
}

func (c *compiler) describeMethods(pos token.Pos, typ types.Type, t *engine.DynamicType) {
	set := types.NewMethodSet(typ)
	if set.Len() == 0 {
		return
	}
	t.Methods = make(map[engine.MethodKey]engine.MethodImpl, set.Len())
	for s := range set.Methods() {
		// A generic method needs type arguments. It is absent from the
		// runtime method set used for reflection and interface dispatch.
		if methodset.Generic(s) {
			continue
		}
		m := s.Obj().(*types.Func)
		sig := m.Signature()
		key := c.methodKey(m)
		if t.Kind.IsInterface() {
			t.Methods[key] = engine.MethodImpl{}
			if c.reflection.methods {
				method := engine.ReflectedMethod{Name: m.Name(), Abstract: c.descriptor(pos, sig).View}
				if !m.Exported() && m.Pkg() != nil {
					method.Path = packagePath(m.Pkg())
				}
				t.Listed = append(t.Listed, method)
			}
			continue
		}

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

func runtimeTypeName(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		return "*" + runtimeTypeName(types.Unalias(p.Elem()))
	}
	if i, ok := t.(*types.Interface); ok && i.Empty() {
		return "interface {}"
	}
	return types.TypeString(t, (*types.Package).Name)
}

// Function-local types carry their enclosing instantiation. An argument
// also needs its declaration ordinal to distinguish two shadowed names.
type localType struct {
	outer   []types.Type
	ordinal int
}

func (c *compiler) indexLocalTypes(body *ast.BlockStmt, outer []types.Type) {
	locals := c.localTypes
	if locals == nil && c.step != nil && len(outer) > 0 {
		if c.step.types.locals == nil {
			c.step.types.locals = make(map[*types.TypeName]localType)
		}
		locals = c.step.types.locals
	}
	if locals == nil || body == nil {
		return
	}
	n := 0
	for node := range ast.Preorder(body) {
		if spec, ok := node.(*ast.TypeSpec); ok && !spec.Assign.IsValid() {
			n++
			locals[c.info.Defs[spec.Name].(*types.TypeName)] = localType{outer, n}
		}
	}
}

func packagePath(p *types.Package) string {
	if p.Path() == scriptPath {
		return p.Name()
	}
	return p.Path()
}

func (c *compiler) typeName(t types.Type, argument bool) string {
	t = types.Unalias(t)
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return types.TypeString(t, packagePath)
	}
	obj := n.Obj()
	local := c.localTypes[obj]
	qualifier := obj.Pkg().Name()
	if argument {
		qualifier = packagePath(obj.Pkg())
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

func (c *compiler) tupleName(items *types.Tuple, variadic bool) string {
	names := make([]string, items.Len())
	last := len(names) - 1
	for i := range names {
		typ := items.At(i).Type()
		if variadic && i == last {
			names[i] = "..."
			typ = typ.Underlying().(*types.Slice).Elem()
		}
		names[i] += c.reflectedName(typ)
	}
	return strings.Join(names, ", ")
}

// Reflect the explicit field names used by ixgo for anonymous records,
// including the effective identifier of an embedded field. This affects
// display only. Field promotion and structural identity use go/types.
func (c *compiler) reflectedName(t types.Type) string {
	t = types.Unalias(t)
	if sig, ok := t.(*types.Signature); ok {
		name := "func(" + c.tupleName(sig.Params(), sig.Variadic()) + ")"
		switch sig.Results().Len() {
		case 0:
			return name
		case 1:
			return name + " " + c.reflectedName(sig.Results().At(0).Type())
		default:
			return name + " (" + c.tupleName(sig.Results(), false) + ")"
		}
	}
	st, ok := t.(*types.Struct)
	if !ok {
		return c.typeName(t, false)
	}
	var b strings.Builder
	b.WriteString("struct {")
	for i := range st.NumFields() {
		f := st.Field(i)
		b.WriteString(" " + f.Name() + " " + c.reflectedName(f.Type()))
		if tag := st.Tag(i); tag != "" {
			b.WriteString(" " + strconv.Quote(tag))
		}
		if i+1 < st.NumFields() {
			b.WriteByte(';')
		} else {
			b.WriteByte(' ')
		}
	}
	b.WriteByte('}')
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
	v := &reflectx.ScriptType{Display: c.reflectedName(t), IsComparable: types.Comparable(t)}
	if t == types.Typ[types.UnsafePointer] {
		v.Path, v.TypeName = "unsafe", "Pointer"
	} else if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil {
		v.Path = packagePath(named.Obj().Pkg())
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
