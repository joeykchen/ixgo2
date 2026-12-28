package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Script values retain their owning instance. A private interface method
// exposes its signature only. Never reflect on the slot representation.
type valueView struct {
	native  reflect.Value
	owner   *Instance
	box     *scriptBox
	address *Slot
	access  reflectx.Access
	private *ReflectedMethod
}

func (i *Instance) valueOf(x any) valueView {
	if v := i.checkedBox(x); v != nil {
		if typ := v.currentType(); typ != v.typ {
			v = &scriptBox{i, typ, v.value}
		}
		return valueView{box: v}
	}
	return valueView{native: reflect.ValueOf(x), owner: i}
}

func valueAt(s Slot) valueView {
	if s.X == nil {
		return valueView{}
	}
	return s.X.(valueView)
}

func (v valueView) valid() bool { return v.private != nil || v.box != nil || v.native.IsValid() }
func (v valueView) slot() Slot {
	if !v.valid() {
		return Slot{}
	}
	return Slot{X: v}
}

func (v valueView) scriptKind() (Kind, bool) {
	if typ := v.boxedType(); typ != nil {
		return typ.Kind, true
	}
	return Void, false
}

func (v valueView) boxedType() *DynamicType {
	if v.box == nil {
		return nil
	}
	return v.box.typ
}

// A reflected reflect.Value has struct kind, but its private fields are
// represented by a single comparable handle. The zero handle is nil.
func (v valueView) holdsReflectValue() bool {
	return v.box != nil && v.box.typ.Kind == ReflectValueKind
}

func (v valueView) typ() Type {
	if v.private != nil {
		return v.private.Abstract
	}
	if v.boxedType() != nil {
		return v.box.currentType().View
	}
	return v.native.Type()
}

func (v valueView) requireExportedMethod(op string) {
	if v.private != nil {
		panic("reflect: " + op + " of unexported method")
	}
}

func (v valueView) canInterface() bool {
	return v.access == reflectx.Public && (v.private != nil || v.box != nil || v.native.CanInterface())
}

func (v valueView) requireInterface() {
	v.requireExportedMethod("Interface")
	if !v.canInterface() {
		panic("reflect.Value.Interface: cannot return value obtained from unexported field or method")
	}
}

func (v valueView) unbox() any {
	v.requireInterface()
	if x := v.box; x != nil {
		if x.typ.Kind.IsInterface() {
			return v.data().X
		}
		return x.typ.box(x.owner, v.data()).X
	}
	return v.native.Interface()
}

func (v valueView) read() reflect.Value {
	if k, ok := v.scriptKind(); ok {
		if k.ScriptOnly() || k == Callable || k.IsInterface() {
			panic("reflect: expected a scalar or sequence")
		}
		return reflect.ValueOf(Value{v.data(), k}.Interface())
	}
	return v.native
}

func reflected(owner *Instance, d *DynamicType, data Slot) valueView {
	if d.Native && !d.Kind.IsInterface() {
		return owner.valueOf(Value{data, d.Kind}.boxed())
	}
	return valueView{box: &scriptBox{owner, d, data}}
}

func (v valueView) fieldPath(path []int) valueView {
	for n, j := range path {
		if n > 0 && reflectx.EmbeddedType(v.typ()) != v.typ() {
			v = v.elem()
		}
		v = v.field(j)
	}
	return v
}

func (v valueView) field(i int) valueView {
	if x := v.box; x != nil {
		f := reflectx.FieldAt(x.typ.View, i)
		d := x.typ.Fields[i]
		field := &v.data().X.(Fields)[i]
		var child valueView
		if v.address != nil {
			child = addressView(x.owner, d, fieldAddress(x.value, i))
		} else {
			child = reflected(x.owner, d, storage.Read(*field))
		}
		child.access = v.access.Field(f.StructField)
		return child
	}
	return v.nativeChild(v.native.Field(i))
}

func (v valueView) nilValue() bool {
	if v.private != nil {
		return false
	}
	if k, ok := v.scriptKind(); ok {
		switch {
		case k.IsSlice():
			return v.sequence().IsNil()
		case k.IsMap(), k.IsChannel(), k.IsInterface(), k == Callable:
			return v.data().X == nil
		case k.IsAddress():
			return nilAddress(v.data())
		}
	}
	return v.read().IsNil()
}

// Both forms of a reflected function address identify script code, never
// a host process address or an individual closure environment.
func (v valueView) scriptFunction() *Function {
	v.requireExportedMethod("Interface")
	if typ := v.boxedType(); typ == nil || typ.Kind != Callable {
		panic("reflect.Value.Pointer requires a script function")
	}
	if c, _ := v.data().X.(*Closure); c != nil {
		return c.Fn
	}
	return nil
}

func (v valueView) kind() reflect.Kind {
	if !v.valid() {
		return reflect.Invalid
	}
	return reflectx.Kind(v.typ())
}

func (q *querySet) readValue(name string, sig reflect.Type, run func(valueView) Slot) {
	q.method(name, sig, func(_ *Instance, r []Slot) { r[0] = run(valueAt(r[0])) })
}

func (q *querySet) bindValueMethods() {
	q.readValue("Pointer", reflect.TypeOf(reflect.Value.Pointer), func(v valueView) Slot {
		if fn := v.scriptFunction(); fn != nil {
			return Slot{I: int(fn.virtualPC(-1))}
		}
		return Slot{}
	})
	q.readValue("UnsafePointer", reflect.TypeOf(reflect.Value.UnsafePointer), func(v valueView) Slot {
		if fn := v.scriptFunction(); fn != nil {
			// No element type: a code identity cannot be dereferenced as data.
			return Slot{X: &opaqueAddress{source: Slot{X: fn}}}
		}
		return Slot{}
	})
	q.readValue("Kind", reflect.TypeOf(reflect.Value.Kind), func(v valueView) Slot { return Slot{I: int(v.kind())} })
	q.readValue("IsZero", reflect.TypeOf(reflect.Value.IsZero), func(v valueView) Slot { return vm.Boolean(v.isZero()) })
	q.readValue("Comparable", reflect.TypeOf(reflect.Value.Comparable), func(v valueView) Slot { return vm.Boolean(v.comparable()) })
	q.method("Equal", reflect.TypeOf(reflect.Value.Equal), func(_ *Instance, r []Slot) {
		r[0] = vm.Boolean(visitedPairs(nil).equal(valueAt(r[0]), valueAt(r[1])))
	})
	q.readValue("IsValid", reflect.TypeOf(reflect.Value.IsValid), func(v valueView) Slot { return vm.Boolean(v.valid()) })
	q.readValue("IsNil", reflect.TypeOf(reflect.Value.IsNil), func(v valueView) Slot { return vm.Boolean(v.nilValue()) })
	q.readValue("Type", reflect.TypeOf(reflect.Value.Type), func(v valueView) Slot { return Slot{X: v.typ()} })
	q.readValue("CanInterface", reflect.TypeOf(reflect.Value.CanInterface), func(v valueView) Slot { return vm.Boolean(v.canInterface()) })
	q.readValue("Interface", reflect.TypeOf(reflect.Value.Interface), func(v valueView) Slot { return Slot{X: v.unbox()} })
	q.readValue("Int", reflect.TypeOf(reflect.Value.Int), func(v valueView) Slot { return Slot{I: int(v.read().Int())} })
	q.readValue("Uint", reflect.TypeOf(reflect.Value.Uint), func(v valueView) Slot { return Slot{I: int(v.read().Uint())} })
	q.readValue("Float", reflect.TypeOf(reflect.Value.Float), func(v valueView) Slot { return vm.Number(v.read().Float()) })
	q.readValue("Complex", reflect.TypeOf(reflect.Value.Complex), func(v valueView) Slot { return vm.Complex(v.read().Complex()) })
	q.readValue("Bool", reflect.TypeOf(reflect.Value.Bool), func(v valueView) Slot { return vm.Boolean(v.read().Bool()) })
	q.readValue("String", reflect.TypeOf(reflect.Value.String), func(v valueView) Slot {
		if v.private != nil || v.box != nil && v.box.typ.Kind != Text {
			return vm.Str("<" + v.typ().String() + " Value>")
		}
		return vm.Str(v.read().String())
	})
	q.method("CanConvert", reflect.TypeOf(reflect.Value.CanConvert), func(_ *Instance, r []Slot) {
		_, ok := valueAt(r[0]).conversion(r[1].X.(Type))
		r[0] = vm.Boolean(ok)
	})
	q.method("Convert", reflect.TypeOf(reflect.Value.Convert), func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).convert(r[1].X.(Type)).slot()
	})
	q.method("FieldByIndex", reflect.TypeOf(reflect.Value.FieldByIndex), func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).fieldPath(sliceOf[int](r[1].X)).slot()
	})
	q.method("FieldByName", reflect.TypeOf(reflect.Value.FieldByName), func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		f, ok := reflectx.FieldByName(v.typ(), r[1].Text())
		r[0] = Slot{}
		if ok {
			r[0] = v.fieldPath(f.Index).slot()
		}
	})
	q.readValue("NumField", reflect.TypeOf(reflect.Value.NumField), func(v valueView) Slot { return Slot{I: reflectx.NumField(v.typ())} })
	q.method("Field", reflect.TypeOf(reflect.Value.Field), func(_ *Instance, r []Slot) { r[0] = valueAt(r[0]).field(r[1].I).slot() })
}

func (v valueView) instance() *Instance {
	if v.box != nil {
		return v.box.owner
	}
	return v.owner
}

func (v valueView) nativeChild(child reflect.Value) valueView {
	return valueView{owner: v.instance(), native: child, access: v.access}
}

// Indexing and interface extraction end the path through an embedded
// field. Its contents still inherit the restriction on private values.
func (v valueView) inheritAccess(child valueView) valueView {
	return child.withAccess(v.access.Inherited())
}

func (v valueView) withAccess(access reflectx.Access) valueView {
	v.access = access
	return v
}

func (i *Instance) newReflection(typ Type) valueView {
	ptr := i.program.code.Reflected[PointerViewOf(typ)]
	if ptr == nil {
		if t, ok := typ.(reflect.Type); ok {
			return valueView{owner: i, native: reflect.New(t)}
		}
		panic("reflect.New: unavailable element type " + typ.String())
	}
	cell := ptr.Elem.Kind.ZeroSlot(ptr.Elem.Shape)
	return reflected(i, ptr, Slot{X: &cell})
}

// Use the live cell on every read. A reflected field or array index remains
// attached after assignment replaces its enclosing value.
func (v valueView) cell() *Slot {
	if v.address != nil {
		return v.address
	}
	return &v.box.value
}

func (v valueView) data() Slot { return storage.Read(*v.cell()) }

func addressView(i *Instance, typ *DynamicType, ptr Slot) valueView {
	addr := resolvePointer(nil, ptr.X, ptr.I)
	if addr == nil {
		elem := reflect.ValueOf(ptr.X).Elem()
		if !typ.Kind.IsScalar() || elem.Type() != typ.Kind.NativeType() {
			return valueView{owner: i, native: elem}
		}
		// A host scalar can be reached through a record field or a direct
		// pointer. Keep that pointer for Addr while reading the live field.
		addr = storage.NewView(nativeFieldCell{elem})
	}
	return valueView{box: &scriptBox{i, typ, ptr}, address: addr}
}

func (v valueView) elem() valueView {
	x := v.box
	if x == nil {
		if v.native.Kind() == reflect.Interface && v.native.CanInterface() {
			return v.inheritAccess(v.owner.valueOf(v.native.Interface()))
		}
		return v.nativeChild(v.native.Elem())
	}
	data := v.data()
	if x.typ.Kind.IsInterface() {
		return v.inheritAccess(x.owner.valueOf(data.X))
	}
	if x.typ.Kind != PointerKind {
		panic("reflect: Elem requires pointer or interface")
	}
	if nilAddress(data) {
		return valueView{}
	}
	child := addressView(x.owner, x.typ.Elem, data)
	child.access = v.access
	return child
}

func (v valueView) addr() valueView {
	if v.address == nil {
		return v.nativeChild(v.native.Addr())
	}
	owner := v.box.owner
	ptr := owner.program.code.Reflected[PointerViewOf(v.typ())]
	if ptr == nil {
		panic("reflect.Value.Addr: unavailable pointer type")
	}
	loc := v.box.value
	if typ := v.boxedType(); typ.Kind.IsArray() {
		loc = arrayReference(loc, v.address)
	}
	out := reflected(owner, ptr, loc)
	return out.withAccess(v.access)
}

func (v valueView) canSet() bool {
	return v.access == reflectx.Public && (v.address != nil || v.native.CanSet())
}

func (v valueView) requireSettable() {
	if !v.canSet() {
		panic("reflect: cannot set unaddressable or private value")
	}
}

func (v valueView) set(src valueView) {
	v.requireSettable()
	if !src.canInterface() {
		panic("reflect: cannot set unaddressable or private value")
	}
	if v.address != nil {
		storage.Store(v.address, src.argument(v.box.owner, v.box.typ))
		return
	}
	v.native.Set(src.nativeArgument())
}

// Keep the interface container intact. Unboxing it would turn nil into
// an invalid Value and permit assignments based on the dynamic type.
func (v valueView) nativeArgument() reflect.Value {
	if v.box == nil {
		v.requireExportedMethod("Interface")
		return v.native
	}
	x := v.unbox()
	if typ := v.boxedType(); !typ.Kind.IsInterface() {
		return reflect.ValueOf(x)
	}
	t := v.boxedType().hostInterface()
	if _, script := x.(*scriptBox); script || t == nil {
		return reflect.ValueOf(&x).Elem()
	}
	if x == nil {
		return reflect.Zero(t)
	}
	return reflect.ValueOf(x).Convert(t)
}

func (q *querySet) bindAddressMethods() {
	q.readValue("Elem", reflect.TypeOf(reflect.Value.Elem), func(v valueView) Slot { return v.elem().slot() })
	q.readValue("Addr", reflect.TypeOf(reflect.Value.Addr), func(v valueView) Slot { return v.addr().slot() })
	q.readValue("CanSet", reflect.TypeOf(reflect.Value.CanSet), func(v valueView) Slot { return vm.Boolean(v.canSet()) })
	q.readValue("CanAddr", reflect.TypeOf(reflect.Value.CanAddr), func(v valueView) Slot {
		return vm.Boolean(v.address != nil || v.native.CanAddr())
	})
	q.method("Set", reflect.TypeOf(reflect.Value.Set), func(_ *Instance, r []Slot) { valueAt(r[0]).set(valueAt(r[1])) })
	q.bindSetters()
}

func (v valueView) allElements(test func(valueView) bool) bool {
	if v.kind() == reflect.Struct {
		for i := range reflectx.NumField(v.typ()) {
			if reflectx.FieldAt(v.typ(), i).Name != "_" && !test(v.field(i)) {
				return false
			}
		}
	} else {
		for i := range v.length() {
			if !test(v.index(i)) {
				return false
			}
		}
	}
	return true
}

func (v valueView) isZero() bool {
	if v.box == nil {
		return v.native.IsZero()
	}
	if v.holdsReflectValue() {
		return v.data().X == nil
	}
	switch v.kind() {
	case reflect.Struct, reflect.Array:
		return v.allElements(valueView.isZero)
	case reflect.Pointer, reflect.Slice, reflect.Chan, reflect.Interface, reflect.Map, reflect.Func, reflect.UnsafePointer:
		return v.nilValue()
	default:
		return v.read().IsZero()
	}
}

// Interface fields may hold private boxes whose pointer identity is
// unrelated to the script value's equality or comparability.
func containsInterface(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Array:
		return containsInterface(t.Elem())
	case reflect.Struct:
		for j := range t.NumField() {
			if containsInterface(t.Field(j).Type) {
				return true
			}
		}
	}
	return false
}

func (v valueView) comparable() bool {
	if !v.valid() || !v.typ().Comparable() {
		return false
	}
	if v.holdsReflectValue() {
		return true
	}
	switch v.kind() {
	case reflect.Interface:
		return v.nilValue() || v.elem().comparable()
	case reflect.Struct, reflect.Array:
		if v.box == nil && !containsInterface(v.native.Type()) {
			return v.native.Comparable()
		}
		return v.allElements(valueView.comparable)
	}
	return true
}
