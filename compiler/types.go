package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/methodset"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/runtime"
)

func (c *compiler) collectSymbols(root *types.Package, libs libraries, sources map[string]runtime.SourcePackage) {
	s := c.p.Symbols
	if s != nil {
		s.Declarations = make(map[string]runtime.Symbol)
		s.Constants = make(map[string]constant.Value)
		s.Types = make(map[string]engine.ReceiverType)
		s.Aliases = map[string]string{root.Name(): ""}
		c.collectPackage(root, "", "")
	}
	// A path outranks a short name. Ambiguity belongs to the package
	// name, even when just one of the packages declares the member.
	counts := make(map[string]int)
	for path := range sources {
		if pkg := libs[path]; pkg != nil {
			counts[pkg.Name()]++
		}
	}
	for path := range sources {
		pkg := libs[path]
		if pkg == nil {
			continue
		}
		prefix, short := path+".", ""
		if n := pkg.Name(); counts[n] == 1 && n != root.Name() && libs[n] == nil {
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

// Accept scalars and records of scalars or empty markers. Aliases may name
// instantiated types, but a declaration with open parameters has no layout.
func (c *compiler) receiverType(obj *types.TypeName) (engine.ReceiverType, bool) {
	if g, ok := obj.Type().(interface{ TypeParams() *types.TypeParamList }); ok && g.TypeParams().Len() != 0 {
		return engine.ReceiverType{}, false
	}
	scalar := func(t types.Type) bool {
		b, ok := t.Underlying().(*types.Basic)
		return ok && b.Kind() != types.UnsafePointer
	}
	t := types.Unalias(obj.Type())
	var h engine.ReceiverType
	if st, ok := t.Underlying().(*types.Struct); ok {
		h.Fields = make([]engine.Kind, st.NumFields())
		for j := range h.Fields {
			f := st.Field(j)
			if !f.Exported() && f.Pkg() != obj.Pkg() {
				return engine.ReceiverType{}, false
			}
			switch {
			case scalar(f.Type()):
				h.Fields[j] = c.directKind(obj.Pos(), obj.Name(), f.Type())
			case isEmptyStruct(f.Type().Underlying()):
				h.Fields[j] = engine.EmptyRecord
			default:
				return engine.ReceiverType{}, false
			}
		}
	} else if !scalar(t) {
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

// Recurse through host parameter types. A spelling such as []Alias
// must compare equal to []int even across separate type checkers.
type signatureKey struct {
	bytes.Buffer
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
		key.WriteString("func")
		if t.Variadic() {
			key.WriteString("...")
		}
		for _, tuple := range []*types.Tuple{t.Params(), t.Results()} {
			key.WriteByte('(')
			for v := range tuple.Variables() {
				key.add(v.Type())
				key.WriteByte(',')
			}
			key.WriteByte(')')
		}
	case *types.Map:
		key.WriteString("map[")
		key.add(t.Key())
		key.WriteByte(']')
		key.add(t.Elem())
	case *types.Pointer:
		key.WriteByte('*')
		key.add(t.Elem())
	case *types.Slice:
		key.WriteString("[]")
		key.add(t.Elem())
	case *types.Array:
		fmt.Fprintf(key, "[%d]", t.Len())
		key.add(t.Elem())
	case *types.Chan:
		fmt.Fprintf(key, "chan%d ", t.Dir())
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
		for i := range t.NumMethods() {
			m := t.Method(i)
			fmt.Fprintf(key, "%q", m.Id())
			key.add(m.Type())
			key.WriteByte(';')
		}
		key.WriteByte('}')
	default:
		types.WriteType(&key.Buffer, t, packagePath)
	}
}

// FindMethod binds an exported method using an equivalent Go declaration.
func FindMethod(i *runtime.Instance, receiver any, method *types.Func) (runtime.Value, error) {
	if method != nil && method.Pkg() != nil {
		if sig, ok := method.Type().(*types.Signature); ok && sig.Recv() != nil && sig.TypeParams().Len() == 0 {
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
	if k == engine.Structure || !k.IsScalar() {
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
	if obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return nil
	}
	if cached, ok := c.bindingCache[obj]; ok {
		return cached
	}
	var fields []reflect.StructField
	if st, ok := n.Underlying().(*types.Struct); ok {
		if k != engine.Structure || n.NumMethods() != 0 && c.Named[packagePath(obj.Pkg())+"."+obj.Name()] == nil {
			return nil
		}
		fields = make([]reflect.StructField, st.NumFields())
		for j := range fields {
			f := st.Field(j)
			basic, ok := types.Unalias(f.Type()).(*types.Basic)
			if !ok || basic.Kind() == types.UnsafePointer || !f.Exported() || f.Embedded() {
				return nil
			}
			fields[j] = engine.NativeField(f.Name(), reflect.StructTag(st.Tag(j)), c.kind(basic, f.Pos()))
		}
	} else if b, ok := n.Underlying().(*types.Basic); !ok || b.Kind() == types.UnsafePointer {
		return nil
	}
	var bound *engine.NativeBinding
	if typ := c.resolveBinding(obj, k, fields); typ != nil {
		bound = &engine.NativeBinding{Typ: typ}
		if k != engine.Structure {
			c.scalarInputs = append(c.scalarInputs, n)
		}
	}
	c.bindingCache[obj] = bound
	return bound
}

func (c *compiler) resolveBinding(obj *types.TypeName, k engine.Kind, fields []reflect.StructField) reflect.Type {
	typ, err := c.BindingTypes.Resolve(packagePath(obj.Pkg()), obj.Name(), k.NativeType(), fields)
	if err != nil {
		c.fail(obj.Pos(), "%v", err)
	}
	return typ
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
	t := &engine.DynamicType{ID: id, Name: runtimeTypeName(typ), Kind: k}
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
	case *types.Array:
		_, named := types.Unalias(u.Elem()).(*types.Named)
		t.Native = !named && !k.ScriptArray()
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
	case *types.Slice:
		// A named element needs script identity on assertion, even
		// when the slice shares the same underlying scalar storage.
		_, named := types.Unalias(u.Elem()).(*types.Named)
		t.Native = !named && !k.ScriptContainer()
	default:
		t.Native = k == engine.AnyKind
	}
	if c.localTypes != nil {
		t.ReflectInfo = &engine.ReflectInfo{View: c.reflectView(typ)}
		if c.p.Reflected == nil {
			c.p.Reflected = make(map[runtime.Type]*engine.DynamicType)
		}
		c.p.Reflected[t.View] = t
		c.reflectCollection(pos, typ, t)
		if ptr, ok := typ.Underlying().(*types.Pointer); ok {
			// Formatting a pointer to a record also needs its field types.
			_, record := ptr.Elem().Underlying().(*types.Struct)
			if c.reflection.address || c.reflection.field && record {
				t.Elem = c.descriptor(pos, types.Unalias(ptr.Elem()))
			}
		} else if c.reflection.address && !k.IsInterface() && k != engine.ReflectValueKind {
			c.descriptor(pos, types.NewPointer(typ))
		}
		if k == engine.Callable {
			c.reflectSignature(pos, typ.Underlying().(*types.Signature), t)
		}
	}
	if t.Native {
		return t
	}
	if k == engine.Structure {
		st := typ.Underlying().(*types.Struct)
		t.Shape = c.recordShape(st, pos)
		if c.reflection.field {
			for i := range st.NumFields() {
				t.Fields = append(t.Fields, c.descriptor(pos, types.Unalias(st.Field(i).Type())))
			}
		}
	} else if k.RecordArray() {
		t.Shape = c.elementShape(pos, typ)
	}
	if types.Comparable(typ) && !k.IsInterface() {
		t.KeyFields = c.keyFields(pos, typ, k)
		t.Key = k.BindKey(t.KeyFields)
	}
	if iface, ok := typ.Underlying().(*types.Interface); ok {
		t.NativeCheck = assertionFor(iface)
	}
	set := types.NewMethodSet(typ)
	if set.Len() != 0 {
		t.Methods = make(map[engine.MethodKey]engine.MethodImpl, set.Len())
	}
	for i := 0; i < set.Len(); i++ {
		s := set.At(i)
		m := s.Obj().(*types.Func)
		// A generic method needs type arguments. It is absent from the
		// runtime method set used for reflection and interface dispatch.
		if methodset.Generic(s) {
			continue
		}
		key := c.methodKey(m)
		if k.IsInterface() {
			t.Methods[key] = engine.MethodImpl{}
			if c.reflection.methods {
				method := engine.ReflectedMethod{Name: m.Name(), Abstract: c.descriptor(pos, m.Signature()).View}
				if !m.Exported() && m.Pkg() != nil {
					method.Path = packagePath(m.Pkg())
				}
				t.Listed = append(t.Listed, method)
			}
		} else {
			id := c.methodTarget(pos, s, m)
			entry := engine.MethodImpl{Body: &engine.Closure{Fn: c.p.Funcs[id]}}
			if len(s.Index()) == 1 {
				entry.Direct = c.directMethod(s.Recv(), m)
			} else if fn := c.declaredBinding(m); fn != nil {
				id := c.methodAdapter(pos, s, m, fn)
				entry.Promoted = &engine.Closure{Fn: c.p.Funcs[id]}
			}
			t.Methods[key] = entry
			if m.Exported() && (c.p.Symbols != nil || c.reflection.methods) {
				if t.ReflectInfo == nil {
					t.ReflectInfo = &engine.ReflectInfo{}
				}
				t.Listed = append(t.Listed, c.reflectMethod(pos, s, id))
			}
		}
	}
	return t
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
	ast.Inspect(body, func(node ast.Node) bool {
		spec, ok := node.(*ast.TypeSpec)
		if ok && !spec.Assign.IsValid() {
			n++
			locals[c.info.Defs[spec.Name].(*types.TypeName)] = localType{outer, n}
		}
		return true
	})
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
	var groups []string
	for _, args := range [][]types.Type{local.outer, slices.Collect(n.TypeArgs().Types())} {
		if len(args) == 0 {
			continue
		}
		names := make([]string, len(args))
		for i := range names {
			names[i] = c.typeName(args[i], true)
		}
		groups = append(groups, strings.Join(names, ","))
	}
	if len(groups) > 0 {
		name += "[" + strings.Join(groups, ";") + "]"
	}
	if argument && local.ordinal > 0 {
		name += "·" + strconv.Itoa(local.ordinal)
	}
	return name
}

func (c *compiler) tupleName(items *types.Tuple, variadic bool) string {
	names := make([]string, items.Len())
	for i := range names {
		typ := types.Unalias(items.At(i).Type())
		if variadic && i == len(names)-1 {
			names[i] = "..." + c.reflectedName(types.Unalias(typ.(*types.Slice).Elem()))
		} else {
			names[i] = c.reflectedName(typ)
		}
	}
	return strings.Join(names, ", ")
}

// Reflect the explicit field names used by ixgo for anonymous records,
// including the effective identifier of an embedded field. This affects
// display only. Field promotion and structural identity use go/types.
func (c *compiler) reflectedName(t types.Type) string {
	if sig, ok := t.(*types.Signature); ok {
		name := "func(" + c.tupleName(sig.Params(), sig.Variadic()) + ")"
		switch sig.Results().Len() {
		case 0:
			return name
		case 1:
			return name + " " + c.tupleName(sig.Results(), false)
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
		if i > 0 {
			b.WriteByte(';')
		}
		f := st.Field(i)
		b.WriteString(" " + f.Name() + " " + c.reflectedName(types.Unalias(f.Type())))
		if tag := st.Tag(i); tag != "" {
			b.WriteString(" " + strconv.Quote(tag))
		}
	}
	if st.NumFields() != 0 {
		b.WriteByte(' ')
	}
	b.WriteByte('}')
	return b.String()
}

// Intern the reflected identity independently of the concrete storage kind.
// In particular, T and the element of *T must refer to the same descriptor.
func (c *compiler) reflectView(t types.Type) runtime.Type {
	t = types.Unalias(t)
	if basic, ok := t.(*types.Basic); ok && basic.Kind() != types.UnsafePointer {
		return c.kind(basic, 0).NativeType()
	}
	if x, ok := t.(*types.Interface); ok && x.Empty() {
		return reflect.TypeFor[any]()
	}
	if s, ok := t.(*types.Slice); ok {
		return engine.SliceViewOf(c.reflectView(s.Elem()))
	}
	if ch, ok := t.(*types.Chan); ok {
		if k := c.channelKind(ch, 0); !k.ScriptChannel() {
			return k.NativeType()
		}
	}
	if m, ok := t.(*types.Map); ok {
		if k := nativeMapKind(m); k != engine.Void {
			return k.NativeType()
		}
	}
	if a, ok := t.(*types.Array); ok {
		if n, ok := c.reflectView(a.Elem()).(reflect.Type); ok {
			return reflect.ArrayOf(int(a.Len()), n)
		}
	}
	if ptr, ok := t.(*types.Pointer); ok {
		return engine.PointerViewOf(c.reflectView(ptr.Elem()))
	}
	id := c.typeID(t)
	if v := c.views[id]; v != nil {
		return v
	}
	// A reflect.Type saved by a previous Eval remains a valid lookup key.
	if c.step != nil {
		if d := c.step.types.prior[id]; d != nil && d.ReflectInfo != nil && d.View != nil {
			return d.View
		}
	}
	if c.views == nil {
		c.views = make(map[int]runtime.Type)
	}
	v := &reflectx.ScriptType{Display: c.reflectedName(t), IsComparable: types.Comparable(t), ReflectKind: c.reflectKind(t)}
	if t == types.Typ[types.UnsafePointer] {
		v.Path, v.TypeName = "unsafe", "Pointer"
	} else if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil {
		v.Path = packagePath(named.Obj().Pkg())
		v.TypeName = strings.TrimPrefix(v.Display, named.Obj().Pkg().Name()+".")
	}
	c.views[id] = v
	switch u := t.Underlying().(type) {
	case *types.Struct:
		v.Fields = c.reflectFields(u)
	case interface{ Elem() types.Type }:
		v.Elem = c.reflectView(u.Elem())
	}
	return v
}

func (c *compiler) reflectKind(t types.Type) reflect.Kind {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		if u.Kind() == types.UnsafePointer {
			return reflect.UnsafePointer
		}
		return c.kind(u, 0).NativeType().Kind()
	case *types.Array:
		return reflect.Array
	case *types.Slice:
		return reflect.Slice
	case *types.Pointer:
		return reflect.Pointer
	case *types.Struct:
		return reflect.Struct
	case *types.Interface:
		return reflect.Interface
	case *types.Signature:
		return reflect.Func
	case *types.Map:
		return reflect.Map
	case *types.Chan:
		return reflect.Chan
	}
	return reflect.Invalid
}
