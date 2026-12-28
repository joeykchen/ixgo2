package engine

import (
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Type describes a script or Go type without exposing VM storage.
type Type reflectx.Type

func viewOf(x any) Type {
	if v, ok := x.(*scriptBox); ok {
		return v.currentType().View
	}
	return reflect.TypeOf(x)
}

func SliceViewOf(t Type) Type {
	if n, ok := t.(reflect.Type); ok {
		return reflect.SliceOf(n)
	}
	if t == nil {
		panic(nilPointerError{})
	}
	return reflectx.Indirect{Elem: t}
}

func PointerViewOf(t Type) Type {
	if n, ok := t.(reflect.Type); ok {
		return reflect.PointerTo(n)
	}
	if t == nil {
		panic(nilPointerError{})
	}
	return reflectx.Indirect{Elem: t, Pointer: true}
}

func (q *querySet) bindReflection() {
	q.bindTypeQueries()
	q.bindTypeConstructors()
	q.bindTypeRelations()
	q.bindSignatureQueries()
	q.bindMethodQueries()
	q.bindValueMethods()
	q.bindAddressMethods()
	q.bindCollections()
	q.bindMapIteration()
	q.bindChannels()

	q.function("reflect.VisibleFields", reflect.TypeOf(reflect.VisibleFields), func(_ *Instance, r []Slot) {
		r[0] = Slot{X: visibleFields(r[0].X.(Type))}
	})
	q.function("reflect.ValueOf", reflect.TypeOf(reflect.ValueOf), func(i *Instance, r []Slot) { r[0] = i.valueOf(r[0].X).slot() })
	q.function("reflect.Indirect", reflect.TypeOf(reflect.Indirect), func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if v.kind() == reflect.Pointer {
			r[0] = v.elem().slot()
		}
	})
	q.function("reflect.Zero", reflect.TypeOf(reflect.Zero), func(i *Instance, r []Slot) {
		t := r[0].X.(Type)
		if d := i.program.code.Reflected[t]; d != nil {
			r[0] = reflected(i, d, d.Kind.ZeroSlot(d.Shape)).slot()
		} else {
			r[0] = valueView{native: reflect.Zero(t.(reflect.Type)), owner: i}.slot()
		}
	})
	q.function("reflect.New", reflect.TypeOf(reflect.New), func(i *Instance, r []Slot) { r[0] = i.newReflection(r[0].X.(Type)).slot() })
	q.function("reflect.MakeFunc", reflect.TypeOf(reflect.MakeFunc), func(i *Instance, r []Slot) { r[0] = i.makeReflection(r[0].X.(Type), r[1]).slot() })
}

// These identity queries use only the VM type view. Interface calls
// such as String on a constant can share them without value reflection.
func (q *querySet) bindTypeIdentity() {
	q.method("String", reflect.TypeOf(reflect.Type.String), func(_ *Instance, r []Slot) { r[0] = vm.Str(r[0].X.(interface{ String() string }).String()) })
	q.method("Kind", reflect.TypeOf(reflect.Type.Kind), func(_ *Instance, r []Slot) { r[0] = Slot{I: int(reflectx.Kind(r[0].X.(Type)))} })
	q.method("Name", reflect.TypeOf(reflect.Type.Name), func(_ *Instance, r []Slot) { r[0] = vm.Str(r[0].X.(Type).Name()) })
	q.method("PkgPath", reflect.TypeOf(reflect.Type.PkgPath), func(_ *Instance, r []Slot) { r[0] = vm.Str(r[0].X.(Type).PkgPath()) })
	q.method("Comparable", reflect.TypeOf(reflect.Type.Comparable), func(_ *Instance, r []Slot) { r[0] = vm.Boolean(r[0].X.(Type).Comparable()) })
}

func (q *querySet) bindTypeQueries() {
	q.method("Len", reflect.TypeOf(reflect.Type.Len), func(i *Instance, r []Slot) {
		r[0] = Slot{I: i.arrayLength(r[0].X.(Type))}
	})
	q.method("Key", reflect.TypeOf(reflect.Type.Key), func(i *Instance, r []Slot) {
		t := r[0].X.(Type)
		if n, ok := t.(reflect.Type); ok {
			r[0] = Slot{X: n.Key()}
		} else if d := i.program.code.Reflected[t]; d != nil && d.MapKey != nil {
			r[0] = Slot{X: d.MapKey.View}
		} else {
			panic("reflect: Key of non-map type")
		}
	})
	q.method("Elem", reflect.TypeOf(reflect.Type.Elem), func(_ *Instance, r []Slot) { r[0] = Slot{X: reflectx.Elem(r[0].X.(Type))} })
	q.method("NumField", reflect.TypeOf(reflect.Type.NumField), func(_ *Instance, r []Slot) { r[0] = Slot{I: reflectx.NumField(r[0].X.(Type))} })
	q.method("Field", reflect.TypeOf(reflect.Type.Field), func(_ *Instance, r []Slot) {
		r[0] = structFieldSlot(reflectx.FieldByIndex(r[0].X.(Type), []int{r[1].I}))
	})
	q.method("FieldByName", reflect.TypeOf(reflect.Type.FieldByName), func(_ *Instance, r []Slot) {
		f, ok := reflectx.FieldByName(r[0].X.(Type), r[1].Text())
		r[0], r[1] = structFieldSlot(f), vm.Boolean(ok)
	})
	q.method("FieldByIndex", reflect.TypeOf(reflect.Type.FieldByIndex), func(_ *Instance, r []Slot) {
		t := r[0].X.(Type)
		r[0] = structFieldSlot(reflectx.FieldByIndex(t, sliceOf[int](r[1].X)))
	})
	exported := func(_ *Instance, r []Slot) { r[0] = vm.Boolean(r[0].X.(Fields)[1].Text() == "") }
	q.method("IsExported", reflect.TypeOf(reflect.StructField.IsExported), exported)
	q.method("IsExported", reflect.TypeOf(reflect.Method.IsExported), exported)
	q.method("Get", reflect.TypeOf(reflect.StructTag.Get), func(_ *Instance, r []Slot) { r[0] = vm.Str(reflect.StructTag(r[0].Text()).Get(r[1].Text())) })
	q.method("Lookup", reflect.TypeOf(reflect.StructTag.Lookup), func(_ *Instance, r []Slot) {
		v, ok := reflect.StructTag(r[0].Text()).Lookup(r[1].Text())
		r[0], r[1] = vm.Str(v), vm.Boolean(ok)
	})
}

func structFieldSlot(f reflectx.Field) Slot {
	return Slot{X: Fields{vm.Str(f.Name), vm.Str(f.PkgPath), {X: f.View}, vm.Str(string(f.Tag)), {I: int(f.Offset)}, {X: f.Index}, vm.Boolean(f.Anonymous)}}
}

func visibleFields(t Type) []Slot {
	fields := reflectx.VisibleFields(t)
	out := make([]Slot, len(fields))
	for j, f := range fields {
		out[j] = structFieldSlot(f)
	}
	return out
}

// A function type owns its signature. Call and MakeFunc share its descriptors
// and are only installed when the program uses the corresponding operation.
type ReflectSignature struct {
	In, Out         []*DynamicType
	Variadic        *DynamicType
	invoke, factory *Function
}

func (t *DynamicType) signature() *ReflectSignature {
	if !t.hasView() || t.Signature == nil {
		panic("reflect: expected a function type")
	}
	return t.Signature
}

func sameSignature(x, y *DynamicType, same func(reflectx.Type, reflectx.Type) bool) bool {
	if !x.hasView() || !y.hasView() || x.Signature == nil || y.Signature == nil {
		return false
	}
	a, b := x.Signature, y.Signature
	equal := func(a, b *DynamicType) bool { return same(a.View, b.View) }
	return (a.Variadic == nil) == (b.Variadic == nil) &&
		slices.EqualFunc(a.In, b.In, equal) && slices.EqualFunc(a.Out, b.Out, equal)
}

func (q *querySet) bindSignatureQueries() {
	bind := func(name string, params func(*ReflectSignature) []*DynamicType, count func(reflect.Type) int, at func(reflect.Type, int) reflect.Type) {
		q.method("Num"+name, reflect.TypeOf(count), func(i *Instance, r []Slot) {
			t := r[0].X.(Type)
			if n, ok := t.(reflect.Type); ok {
				r[0] = Slot{I: count(n)}
			} else {
				r[0] = Slot{I: len(params(i.program.code.Reflected[t].signature()))}
			}
		})
		q.method(name, reflect.TypeOf(at), func(i *Instance, r []Slot) {
			t, j := r[0].X.(Type), r[1].I
			if n, ok := t.(reflect.Type); ok {
				r[0] = Slot{X: at(n, j)}
			} else {
				r[0] = Slot{X: params(i.program.code.Reflected[t].signature())[j].View}
			}
		})
	}
	bind("In", func(s *ReflectSignature) []*DynamicType { return s.In }, reflect.Type.NumIn, reflect.Type.In)
	bind("Out", func(s *ReflectSignature) []*DynamicType { return s.Out }, reflect.Type.NumOut, reflect.Type.Out)
	q.method("IsVariadic", reflect.TypeOf(reflect.Type.IsVariadic), func(i *Instance, r []Slot) {
		t := r[0].X.(Type)
		if n, ok := t.(reflect.Type); ok {
			r[0] = vm.Boolean(n.IsVariadic())
		} else {
			r[0] = vm.Boolean(i.program.code.Reflected[t].signature().Variadic != nil)
		}
	})
}

func (q *querySet) bindTypeRelations() {
	bind := func(name string, sig reflect.Type, match func(*Instance, Type, Type) bool) {
		q.method(name, sig, func(i *Instance, r []Slot) {
			r[0] = vm.Boolean(match(i, r[0].X.(Type), r[1].X.(Type)))
		})
	}
	bind("AssignableTo", reflect.TypeOf(reflect.Type.AssignableTo), (*Instance).assignable)
	bind("ConvertibleTo", reflect.TypeOf(reflect.Type.ConvertibleTo), (*Instance).convertible)
	bind("Implements", reflect.TypeOf(reflect.Type.Implements), func(i *Instance, src, dst Type) bool {
		if reflectx.Kind(dst) != reflect.Interface {
			panic("reflect: Implements requires interface type")
		}
		return i.assignable(src, dst)
	})
}

func (i *Instance) assignable(src, dst Type) bool {
	return i.related(src, dst, false)
}

func (i *Instance) convertible(src, dst Type) bool {
	return i.related(src, dst, true)
}

// Native values retain Go's method sets. Script interfaces use the same
// method identities as ordinary dispatch.
func (i *Instance) related(src, dst Type, convert bool) bool {
	if src == dst || dst == reflect.TypeFor[any]() {
		return true
	}
	if a, ok := src.(reflect.Type); ok {
		if b, ok := dst.(reflect.Type); ok {
			if convert {
				return a.ConvertibleTo(b)
			}
			return a.AssignableTo(b)
		}
	}
	x, y := i.program.code.Reflected[src], i.program.code.Reflected[dst]
	if y != nil && y.Kind.IsInterface() {
		return len(y.Methods) == 0 || x != nil && reflectx.Implements(x.Methods, y.Methods)
	}
	bothNamed := src.Name() != "" && dst.Name() != ""
	if !convert && bothNamed {
		return false
	}
	sk, dk := reflectx.Kind(src), reflectx.Kind(dst)
	if sk == dk {
		if sk == reflect.Chan && !bothNamed && x != nil && y != nil && y.Kind.accepts(x.Kind) && x.Elem == y.Elem {
			return true
		}
		// Only unnamed pointers can drop the names of their base types.
		if convert && sk == reflect.Pointer && src.Name() == "" && dst.Name() == "" {
			src, dst = reflectx.Elem(src), reflectx.Elem(dst)
		}
		return i.sameUnderlying(src, dst, convert)
	}
	if !convert {
		return false
	}
	if a := reflectx.SliceArrayTarget(src, dst); a != nil {
		return reflectx.Elem(src) == reflectx.Elem(a)
	}
	a, b := i.conversionType(src), i.conversionType(dst)
	return a != nil && b != nil && a.ConvertibleTo(b)
}

// Conversion ignores struct tags through unnamed components. A nested
// defined type retains its identity, even when its layout is identical.
func (i *Instance) sameUnderlying(src, dst Type, ignoreTags bool) bool {
	if src == dst {
		return true
	}
	if reflectx.Kind(src) != reflectx.Kind(dst) {
		return false
	}
	same := func(a, b reflectx.Type) bool {
		return a == b || ignoreTags && a.Name() == "" && b.Name() == "" && i.sameUnderlying(a, b, true)
	}
	x, y := i.program.code.Reflected[src], i.program.code.Reflected[dst]
	switch reflectx.Kind(src) {
	case reflect.Pointer, reflect.Slice:
		return same(reflectx.Elem(src), reflectx.Elem(dst))
	case reflect.Chan, reflect.Array:
		return x != nil && y != nil && x.Kind == y.Kind && same(x.Elem.View, y.Elem.View)
	case reflect.Map:
		return x != nil && y != nil && same(x.Elem.View, y.Elem.View) && same(x.MapKey.View, y.MapKey.View)
	case reflect.Struct:
		return reflectx.IdenticalFields(src, dst, ignoreTags, same)
	case reflect.Interface:
		return x != nil && y != nil && len(x.Methods) == 0 && len(y.Methods) == 0
	case reflect.Func:
		return sameSignature(x, y, same)
	}
	return true
}

// Native scalar conversions include numeric widths and string conversions.
// Only []byte and []rune with their actual built-in element types qualify.
func (i *Instance) conversionType(t Type) reflect.Type {
	if n, ok := t.(reflect.Type); ok {
		return n
	}
	if d := i.program.code.Reflected[t]; d != nil {
		if d.Kind.IsScalar() || (d.Kind == ByteSlice || d.Kind == RuneSlice) && d.Elem.Native {
			return d.Kind.NativeType()
		}
	}
	return nil
}

// The storage already has the right layout for an assignment or a
// same-kind conversion. Copy value types and retain references.
func (v valueView) retype(t *DynamicType) Slot {
	if v.box != nil {
		return t.copy(v.data())
	}
	if t.Kind == PointerKind {
		if v.native.IsNil() {
			return Slot{}
		}
		return Slot{X: v.native.Interface()}
	}
	return nativeSlot(v.native, t.Kind)
}

func (i *Instance) arrayLength(t Type) int {
	if n, ok := t.(reflect.Type); ok {
		return n.Len()
	}
	if d := i.program.code.Reflected[t]; d != nil && d.Kind.IsArray() {
		return d.Kind.ArrayLen()
	}
	panic("reflect: Len of non-array type " + t.String())
}

// Slice length is a value constraint. ConvertibleTo only checks the types.
func (v valueView) conversion(dst Type) (array Type, ok bool) {
	i := v.instance()
	src := v.typ()
	if !i.convertible(src, dst) {
		return nil, false
	}
	array = reflectx.SliceArrayTarget(src, dst)
	return array, array == nil || v.length() >= i.arrayLength(array)
}

// StructOf may supply a native struct with different field tags. Copy
// through the declared fields, then drop the temporary's addressability.
func (v valueView) convertStruct(dst Type, script *DynamicType) valueView {
	if script == nil {
		script = v.box.typ
	}
	i := v.instance()
	x := i.newReflection(dst).elem()
	v = v.withAccess(reflectx.Public) // convert restores the source access on the result
	for j, t := range script.Fields {
		if reflectx.FieldAt(script.View, j).Name == "_" {
			continue
		}
		f, g := v.field(j), x.field(j)
		switch {
		case t.Kind == Structure:
			f = f.convert(g.typ())
		case t.Kind == PointerKind && f.nilValue():
			continue
		case !t.Native:
			// A VM reference cannot be replaced with a detached native copy.
			panic("reflect: field has no shared native representation")
		}
		g.set(f)
	}
	return i.valueOf(x.unbox())
}

func (v valueView) convert(dst Type) valueView {
	array, ok := v.conversion(dst)
	if !ok {
		panic("reflect: cannot convert " + v.typ().String() + " to " + dst.String())
	}
	i := v.instance()
	t := i.program.code.Reflected[dst]
	var out valueView
	switch {
	case t != nil && t.Kind.IsInterface():
		x := v.withAccess(reflectx.Public)
		out = reflected(i, t, x.argument(i, t))
	case array != nil && t != nil:
		// Share the VM cast for array snapshots, pointer aliases and nil.
		k := i.program.code.Reflected[array].Kind
		r := []Slot{{X: v.sequence().Interface()}}
		(&ArrayCast{Kind: k, Pointer: t.Kind == PointerKind}).bind()(r)
		out = reflected(i, t, r[0])
	case reflectx.Kind(dst) == reflect.Struct && (v.box == nil) != (t == nil):
		out = v.convertStruct(dst, t)
	case t != nil && (v.box != nil || !t.Native) && v.kind() == reflectx.Kind(dst):
		out = reflected(i, t, v.retype(t))
	default:
		n := v.read().Convert(i.conversionType(dst))
		if t != nil && !t.Native {
			out = reflected(i, t, nativeSlot(n, t.Kind))
		} else {
			out = v.nativeChild(n)
		}
	}
	return out.withAccess(v.access)
}
