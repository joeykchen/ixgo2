package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/reflectx"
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

func (v valueView) typ() Type {
	if v.private != nil {
		return v.private.Abstract
	}
	if v.box != nil {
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

func (v valueView) unbox() any {
	v.requireExportedMethod("Interface")
	if !v.canInterface() {
		panic("reflect.Value.Interface: cannot return value obtained from unexported field or method")
	}
	if x := v.box; x != nil {
		if x.typ.Kind.IsInterface() {
			return v.data().X
		}
		return x.typ.box(x.owner, v.data()).X
	}
	return v.native.Interface()
}

func (v valueView) read() reflect.Value {
	if x := v.box; x != nil {
		k := x.typ.Kind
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
			owner := x.value.X
			if x.value.I != 0 {
				owner = fieldOwner{owner, x.value.I}
			}
			child = addressView(x.owner, d, Slot{X: owner, I: i + 1})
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
	if x := v.box; x != nil {
		if x.typ.Kind.IsSlice() {
			return v.sequence().IsNil()
		}
		if x.typ.Kind.IsMap() || x.typ.Kind.IsChannel() {
			return v.data().X == nil
		}
		switch k := x.typ.Kind; k {
		case Callable, InterfaceKind, ErrorKind, AnyKind:
			return v.data().X == nil
		case PointerKind, OpaqueKind:
			data := v.data()
			return data.X == nil && data.I == 0
		}
	}
	return v.read().IsNil()
}

// Both forms of a reflected function address identify script code, never
// a host process address or an individual closure environment.
func (v valueView) scriptFunction() *Function {
	v.requireExportedMethod("Interface")
	if v.box == nil || v.box.typ.Kind != Callable {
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

func (v valueView) length() int {
	if x := v.box; x != nil {
		switch k := x.typ.Kind; {
		case k.IsArray():
			return k.ArrayLen()
		case k.IsSlice():
			return v.sequence().Len()
		case k.IsMap():
			return mapLength(v.data())
		case k.IsChannel():
			return v.channelSize(OpChanLen)
		}
	}
	return v.read().Len()
}

func (q *querySet) bindValueMethods() {
	add := func(name string, fn any, run func(valueView) Slot) {
		q.method(name, fn, func(_ *Instance, r []Slot) { r[0] = run(valueAt(r[0])) })
	}
	add("Pointer", reflect.Value.Pointer, func(v valueView) Slot {
		if fn := v.scriptFunction(); fn != nil {
			return Slot{I: int(trace.PC(fn.ID, -1))}
		}
		return Slot{}
	})
	add("UnsafePointer", reflect.Value.UnsafePointer, func(v valueView) Slot {
		if fn := v.scriptFunction(); fn != nil {
			// No element type: a code identity cannot be dereferenced as data.
			return Slot{X: &opaqueAddress{source: Slot{X: fn}}}
		}
		return Slot{}
	})
	add("Kind", reflect.Value.Kind, func(v valueView) Slot { return Slot{I: int(v.kind())} })
	add("IsZero", reflect.Value.IsZero, func(v valueView) Slot { return Slot{B: v.isZero()} })
	add("Comparable", reflect.Value.Comparable, func(v valueView) Slot { return Slot{B: v.comparable()} })
	q.method("Equal", reflect.Value.Equal, func(_ *Instance, r []Slot) {
		r[0] = Slot{B: visitedPairs(nil).equal(valueAt(r[0]), valueAt(r[1]))}
	})
	add("IsValid", reflect.Value.IsValid, func(v valueView) Slot { return Slot{B: v.valid()} })
	add("IsNil", reflect.Value.IsNil, func(v valueView) Slot { return Slot{B: v.nilValue()} })
	add("Type", reflect.Value.Type, func(v valueView) Slot { return Slot{X: v.typ()} })
	add("CanInterface", reflect.Value.CanInterface, func(v valueView) Slot { return Slot{B: v.canInterface()} })
	add("Interface", reflect.Value.Interface, func(v valueView) Slot { return Slot{X: v.unbox()} })
	add("Int", reflect.Value.Int, func(v valueView) Slot { return Slot{I: int(v.read().Int())} })
	add("Uint", reflect.Value.Uint, func(v valueView) Slot { return Slot{I: int(v.read().Uint())} })
	add("Float", reflect.Value.Float, func(v valueView) Slot { return Slot{F: v.read().Float()} })
	add("Complex", reflect.Value.Complex, func(v valueView) Slot { return ComplexSlot(v.read().Complex()) })
	add("Bytes", reflect.Value.Bytes, func(v valueView) Slot { return Slot{X: v.sequence().Bytes()} })
	add("Bool", reflect.Value.Bool, func(v valueView) Slot { return Slot{B: v.read().Bool()} })
	add("String", reflect.Value.String, func(v valueView) Slot {
		if v.private != nil || v.box != nil && v.box.typ.Kind != Text {
			return Slot{Text: "<" + v.typ().String() + " Value>"}
		}
		return Slot{Text: v.read().String()}
	})
	add("Len", reflect.Value.Len, func(v valueView) Slot { return Slot{I: v.length()} })
	add("Cap", reflect.Value.Cap, func(v valueView) Slot {
		if v.box != nil && v.box.typ.Kind.IsChannel() {
			return Slot{I: v.channelSize(OpChanCap)}
		}
		return Slot{I: v.sequence().Cap()}
	})
	q.method("CanConvert", reflect.Value.CanConvert, func(_ *Instance, r []Slot) {
		_, ok := valueAt(r[0]).conversion(r[1].X.(Type))
		r[0] = Slot{B: ok}
	})
	q.method("Convert", reflect.Value.Convert, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).convert(r[1].X.(Type)).slot()
	})
	q.method("FieldByIndex", reflect.Value.FieldByIndex, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).fieldPath(sliceOf[int](r[1].X)).slot()
	})
	q.method("FieldByName", reflect.Value.FieldByName, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		f, ok := reflectx.FieldByName(v.typ(), r[1].Text)
		r[0] = Slot{}
		if ok {
			r[0] = v.fieldPath(f.Index).slot()
		}
	})
	add("NumField", reflect.Value.NumField, func(v valueView) Slot { return Slot{I: reflectx.NumField(v.typ())} })
	q.method("Field", reflect.Value.Field, func(_ *Instance, r []Slot) { r[0] = valueAt(r[0]).field(r[1].I).slot() })
	q.method("Index", reflect.Value.Index, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		r[0] = v.index(r[1].I).slot()
	})
}

// Private record storage must never become a native reflect.Value.
func (v valueView) index(i int) valueView {
	var child valueView
	x := v.box
	a := v.sequence()
	if x == nil || x.typ.Elem == nil || x.typ.Elem.Native && !x.typ.Kind.ScriptContainer() {
		child = v.nativeChild(a.Index(i))
	} else {
		var cell *Slot
		if v.usesSlots() {
			cell = &a.Interface().([]Slot)[i]
		} else {
			_ = a.Index(i) // bounds are checked when Index is called
			cell = storage.NewView(sequenceCell{a, i, x.typ.Kind.Sequence()})
		}
		if x.typ.Kind.IsArray() && v.address == nil {
			child = reflected(x.owner, x.typ.Elem, storage.Read(*cell))
		} else {
			child = addressView(x.owner, x.typ.Elem, Slot{X: cell})
		}
	}
	child.access = v.access.Inherited()
	return child
}

func (v valueView) borrowArray() any {
	v.box.owner.finalizers.borrow(v.box.value, 0)
	return arrayElements(v.address, OpArrayView)
}

// Use the backing sequence only for typed element access and bulk
// operations. Interface() still boxes the declared script type.
func (v valueView) sequence() reflect.Value {
	if v.box == nil {
		return v.native
	}
	k := v.box.typ.Kind
	if k.IsArray() {
		if v.address != nil {
			return reflect.ValueOf(v.borrowArray())
		}
		if k.ScriptArray() {
			return reflect.ValueOf(v.data().X)
		}
	}
	if k.IsSlice() {
		raw := v.data().X
		if raw == nil {
			raw = k.Sequence().zero
		}
		return reflect.ValueOf(raw)
	}
	return v.read()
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
		return valueView{owner: i, native: reflect.ValueOf(ptr.X).Elem()}
	}
	return valueView{box: &scriptBox{i, typ, ptr}, address: addr}
}

func (v valueView) elem() valueView {
	x := v.box
	if x == nil {
		if v.native.Kind() == reflect.Interface && v.native.CanInterface() {
			child := v.owner.valueOf(v.native.Interface())
			child.access = v.access.Inherited()
			return child
		}
		return v.nativeChild(v.native.Elem())
	}
	data := v.data()
	var child valueView
	switch {
	case x.typ.Kind.IsInterface():
		child = x.owner.valueOf(data.X)
		child.access = v.access.Inherited()
	case x.typ.Kind == PointerKind:
		if v.nilValue() {
			return valueView{}
		}
		child = addressView(x.owner, x.typ.Elem, data)
		child.access = v.access
	default:
		panic("reflect: Elem requires pointer or interface")
	}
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
	if v.box.typ.Kind.IsArray() {
		loc = arrayReference(loc, v.address)
	}
	out := reflected(owner, ptr, loc)
	out.access = v.access
	return out
}

func (v valueView) canSet() bool {
	return v.access == reflectx.Public && (v.address != nil || v.native.CanSet())
}

func (v valueView) set(src valueView) {
	if !v.canSet() || !src.canInterface() {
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
	if !v.box.typ.Kind.IsInterface() {
		return reflect.ValueOf(x)
	}
	t := v.box.typ.hostInterface()
	if _, script := x.(*scriptBox); script || t == nil {
		return reflect.ValueOf(&x).Elem()
	}
	if x == nil {
		return reflect.Zero(t)
	}
	return reflect.ValueOf(x).Convert(t)
}

func (v valueView) setInt(n int64) {
	if !v.canSet() {
		panic("reflect: cannot set unaddressable or private value")
	}
	if v.address == nil {
		v.native.SetInt(n)
		return
	}
	k := v.box.typ.Kind
	if !k.IsInteger() || k >= UintKind {
		panic("reflect: SetInt requires signed integer")
	}
	if k.Narrow() {
		n = int64(narrowInteger(int(n), k))
	}
	storage.Store(v.address, Slot{I: int(n)})
}

func (q *querySet) bindAddressMethods() {
	q.method("Elem", reflect.Value.Elem, func(_ *Instance, r []Slot) { r[0] = valueAt(r[0]).elem().slot() })
	q.method("Addr", reflect.Value.Addr, func(_ *Instance, r []Slot) { r[0] = valueAt(r[0]).addr().slot() })
	q.method("CanSet", reflect.Value.CanSet, func(_ *Instance, r []Slot) { r[0] = Slot{B: valueAt(r[0]).canSet()} })
	q.method("CanAddr", reflect.Value.CanAddr, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		r[0] = Slot{B: v.address != nil || v.native.CanAddr()}
	})
	q.method("Set", reflect.Value.Set, func(_ *Instance, r []Slot) { valueAt(r[0]).set(valueAt(r[1])) })
	q.method("SetInt", reflect.Value.SetInt, func(_ *Instance, r []Slot) { valueAt(r[0]).setInt(int64(r[1].I)) })
}

// A nil set selects Go equality. DeepEqual follows references and breaks
// cycles only after the two values have passed their type and length checks.
type visitedPairs map[visitPair]bool

type visitPair struct {
	typ  Type
	x, y any
}

func (v valueView) identity() any {
	if v.box == nil {
		return v.native.Pointer()
	}
	raw := v.data()
	if v.box.typ.Kind == PointerKind {
		return pointerKey(raw)
	}
	return reflect.ValueOf(raw.X).Pointer()
}

func (seen visitedPairs) visited(a, b valueView) bool {
	x, y := a.identity(), b.identity()
	if x == y {
		return true
	}
	pair := visitPair{a.typ(), x, y}
	if seen[pair] {
		return true
	}
	seen[pair] = true
	return false
}

func (seen visitedPairs) equal(a, b valueView) bool {
	if a.kind() == reflect.Interface {
		a = a.elem()
	}
	if b.kind() == reflect.Interface {
		b = b.elem()
	}
	if !a.valid() || !b.valid() {
		return a.valid() == b.valid()
	}
	if a.typ() != b.typ() {
		return false
	}
	if seen == nil && !a.typ().Comparable() {
		panic("reflect.Value.Equal: values of type " + a.typ().String() + " are not comparable")
	}
	switch a.kind() {
	case reflect.Pointer:
		if seen == nil {
			return a.identity() == b.identity()
		}
		if a.nilValue() || b.nilValue() {
			return a.nilValue() == b.nilValue()
		}
		return seen.visited(a, b) || seen.equal(a.elem(), b.elem())
	case reflect.Slice, reflect.Map:
		if a.nilValue() || b.nilValue() {
			return a.nilValue() == b.nilValue()
		}
		if a.length() != b.length() {
			return false
		}
		if seen.visited(a, b) {
			return true
		}
		if a.kind() == reflect.Map {
			it := a.mapRange()
			for it.next() {
				if !seen.equal(it.current(false), b.mapIndex(it.current(true))) {
					return false
				}
			}
			return true
		}
		fallthrough
	case reflect.Array:
		if a.box == nil && b.box == nil && a.native.Type().Elem().Kind() != reflect.Interface && a.native.CanInterface() && b.native.CanInterface() {
			if seen == nil {
				return a.native.Equal(b.native)
			}
			return reflect.DeepEqual(a.native.Interface(), b.native.Interface())
		}
		for i := range a.length() {
			if !seen.equal(a.index(i), b.index(i)) {
				return false
			}
		}
		return true
	case reflect.Struct:
		if a.box == nil && b.box == nil {
			if seen == nil {
				return a.native.Equal(b.native)
			}
			return reflect.DeepEqual(a.native.Interface(), b.native.Interface())
		}
		for i := range reflectx.NumField(a.typ()) {
			if seen == nil && reflectx.FieldAt(a.typ(), i).Name == "_" {
				continue
			}
			if !seen.equal(a.field(i), b.field(i)) {
				return false
			}
		}
		return true
	case reflect.Func:
		return a.nilValue() && b.nilValue()
	}
	if a.box != nil && b.box != nil && a.box.typ.Key != nil {
		key := a.box.typ.Key
		return key(a.data()) == key(b.data())
	}
	return a.read().Equal(b.read())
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
	switch v.kind() {
	case reflect.Struct, reflect.Array:
		return v.allElements(valueView.isZero)
	case reflect.Pointer, reflect.Slice, reflect.Chan, reflect.Interface, reflect.Map, reflect.Func, reflect.UnsafePointer:
		return v.nilValue()
	default:
		return v.read().IsZero()
	}
}

func (v valueView) comparable() bool {
	if !v.valid() || !v.typ().Comparable() {
		return false
	}
	switch v.kind() {
	case reflect.Interface:
		return v.nilValue() || v.elem().comparable()
	case reflect.Struct, reflect.Array:
		if v.box == nil {
			return v.native.Comparable()
		}
		return v.allElements(valueView.comparable)
	}
	return true
}
