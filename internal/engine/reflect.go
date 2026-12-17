package engine

import (
	"reflect"
	"slices"

	"github.com/goplus/ixgo2/internal/reflectx"
)

// Type describes a script or Go type without exposing VM storage.
type Type interface {
	String() string
	Name() string
	PkgPath() string
	Comparable() bool
}

type ScriptType struct {
	Display, TypeName, Path string
	IsComparable            bool
	ReflectKind             reflect.Kind
	Elem                    Type
	Fields                  []TypeField
}

func (t *ScriptType) Kind() reflect.Kind { return t.ReflectKind }
func (t *ScriptType) String() string     { return t.Display }
func (t *ScriptType) Name() string       { return t.TypeName }
func (t *ScriptType) PkgPath() string    { return t.Path }
func (t *ScriptType) Comparable() bool   { return t.IsComparable }

type indirectView struct {
	elem    Type
	pointer bool
}

func (t indirectView) Kind() reflect.Kind {
	if t.pointer {
		return reflect.Pointer
	}
	return reflect.Slice
}
func (t indirectView) String() string {
	if t.pointer {
		return "*" + t.elem.String()
	}
	return "[]" + t.elem.String()
}
func (indirectView) Name() string       { return "" }
func (indirectView) PkgPath() string    { return "" }
func (t indirectView) Comparable() bool { return t.pointer }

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
		panic(nilInterfaceMethod)
	}
	return indirectView{elem: t}
}

func PointerViewOf(t Type) Type {
	if n, ok := t.(reflect.Type); ok {
		return reflect.PointerTo(n)
	}
	if t == nil {
		panic(nilInterfaceMethod)
	}
	return indirectView{t, true}
}

func elementView(t Type) Type {
	switch v := t.(type) {
	case reflect.Type:
		return v.Elem()
	case indirectView:
		return v.elem
	case *ScriptType:
		if v.Elem != nil {
			return v.Elem
		}
	}
	panic("reflect: Elem of invalid type " + t.String())
}

func (q *querySet) bindReflection() {
	query := q.method
	bindTypeMethods(query)
	bindTypeRelations(query)
	bindSignatureQueries(query)
	query("Len", reflect.Type.Len, func(i *Instance, r []Slot) {
		r[0] = Slot{I: i.arrayLength(r[0].X.(Type))}
	})
	bind := func(name string, method any, run func([]Slot)) {
		query(name, method, func(_ *Instance, r []Slot) { run(r) })
	}
	bind("String", reflect.Type.String, func(r []Slot) { r[0] = Slot{Text: r[0].X.(interface{ String() string }).String()} })
	bind("Kind", reflect.Type.Kind, func(r []Slot) { r[0] = Slot{I: int(typeKind(r[0].X.(Type)))} })
	bind("Name", reflect.Type.Name, func(r []Slot) { r[0] = Slot{Text: r[0].X.(Type).Name()} })
	bind("PkgPath", reflect.Type.PkgPath, func(r []Slot) { r[0] = Slot{Text: r[0].X.(Type).PkgPath()} })
	bind("Comparable", reflect.Type.Comparable, func(r []Slot) { r[0] = Slot{B: r[0].X.(Type).Comparable()} })
	query("Key", reflect.Type.Key, func(i *Instance, r []Slot) {
		t := r[0].X.(Type)
		if n, ok := t.(reflect.Type); ok {
			r[0] = Slot{X: n.Key()}
		} else if d := i.program.code.Reflected[t]; d != nil && d.MapKey != nil {
			r[0] = Slot{X: d.MapKey.View}
		} else {
			panic("reflect: Key of non-map type")
		}
	})
	bind("Elem", reflect.Type.Elem, func(r []Slot) { r[0] = Slot{X: elementView(r[0].X.(Type))} })
	bind("NumField", reflect.Type.NumField, func(r []Slot) { r[0] = Slot{I: fieldCount(r[0].X.(Type))} })
	bind("Field", reflect.Type.Field, func(r []Slot) { r[0] = structFieldSlot(fieldAt(r[0].X.(Type), r[1].I)) })
	bind("FieldByName", reflect.Type.FieldByName, func(r []Slot) {
		f, ok := fieldByName(r[0].X.(Type), r[1].Text)
		r[0], r[1] = structFieldSlot(f), Slot{B: ok}
	})
	bind("FieldByIndex", reflect.Type.FieldByIndex, func(r []Slot) {
		t := r[0].X.(Type)
		var f TypeField
		for _, i := range sliceOf[int](r[1].X) {
			f = fieldAt(t, i)
			t = embeddedType(f.View)
		}
		r[0] = structFieldSlot(f)
	})
	exported := func(r []Slot) { r[0] = Slot{B: r[0].X.(Fields)[1].Text == ""} }
	bind("IsExported", reflect.StructField.IsExported, exported)
	bind("IsExported", reflect.Method.IsExported, exported)
	bind("Get", reflect.StructTag.Get, func(r []Slot) { r[0] = Slot{Text: reflect.StructTag(r[0].Text).Get(r[1].Text)} })
	bind("Lookup", reflect.StructTag.Lookup, func(r []Slot) {
		v, ok := reflect.StructTag(r[0].Text).Lookup(r[1].Text)
		r[0], r[1] = Slot{Text: v}, Slot{B: ok}
	})
	function := func(name string, expr any, run NativeQueryFunc) {
		q.function("reflect."+name, expr, run)
	}
	function("VisibleFields", reflect.VisibleFields, func(_ *Instance, r []Slot) {
		r[0] = Slot{X: visibleFields(r[0].X.(Type))}
	})
	function("ValueOf", reflect.ValueOf, func(i *Instance, r []Slot) { r[0] = i.valueOf(r[0].X).slot() })
	function("Indirect", reflect.Indirect, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if v.kind() == reflect.Pointer {
			r[0] = v.elem().slot()
		}
	})
	function("Zero", reflect.Zero, func(i *Instance, r []Slot) {
		t := r[0].X.(Type)
		if d := i.program.code.Reflected[t]; d != nil {
			r[0] = reflected(i, d, d.Kind.ZeroSlot(d.Shape)).slot()
		} else {
			r[0] = valueView{native: reflect.Zero(t.(reflect.Type)), owner: i}.slot()
		}
	})
	function("New", reflect.New, func(i *Instance, r []Slot) { r[0] = i.newReflection(r[0].X.(Type)).slot() })
	function("MakeFunc", reflect.MakeFunc, func(i *Instance, r []Slot) { r[0] = i.makeReflection(r[0].X.(Type), r[1]).slot() })
	bindMapIteration(bind)
	q.bindChannels(function, bind)
	bindCollections(function, bind)
	bind("CanConvert", reflect.Value.CanConvert, func(r []Slot) {
		_, ok := valueAt(r[0]).conversion(r[1].X.(Type))
		r[0] = Slot{B: ok}
	})
	bind("Convert", reflect.Value.Convert, func(r []Slot) {
		r[0] = valueAt(r[0]).convert(r[1].X.(Type)).slot()
	})
	bindAddressMethods(bind)
	bindValueMethods(bind)
	bindMethodQueries(bind)
}

type TypeField = reflectx.Field[Type]

func structFieldSlot(f TypeField) Slot {
	return Slot{X: Fields{{Text: f.Name}, {Text: f.PkgPath}, {X: f.View}, {Text: string(f.Tag)}, {I: int(f.Offset)}, {X: f.Index}, {B: f.Anonymous}}}
}

func fieldCount(t Type) int {
	switch v := t.(type) {
	case reflect.Type:
		return v.NumField()
	case *ScriptType:
		if v.Fields != nil {
			return len(v.Fields)
		}
	}
	panic("reflect: NumField of non-struct type " + t.String())
}

// FieldType looks up a struct field in a script or native type by index.
func FieldType(t Type, i int) (Type, bool) {
	switch x := t.(type) {
	case *ScriptType:
		if i >= 0 && i < len(x.Fields) {
			return x.Fields[i].View, true
		}
	case reflect.Type:
		if x.Kind() == reflect.Struct && i >= 0 && i < x.NumField() {
			return x.Field(i).Type, true
		}
	}
	return nil, false
}

func fieldAt(t Type, i int) TypeField {
	if n, ok := t.(reflect.Type); ok {
		f := n.Field(i)
		return TypeField{StructField: f, View: f.Type}
	}
	if i < 0 || i >= fieldCount(t) {
		panic("reflect: Field index out of bounds")
	}
	f := t.(*ScriptType).Fields[i]
	f.Index = []int{i}
	return f
}

func embeddedType(t Type) Type {
	switch x := t.(type) {
	case indirectView:
		if x.pointer {
			return x.elem
		}
	case reflect.Type:
		if x.Kind() == reflect.Pointer {
			return x.Elem()
		}
	}
	return t
}

var structFields reflectx.Fields[Type] = func(t Type) (Type, []TypeField) {
	t = embeddedType(t)
	switch x := t.(type) {
	case *ScriptType:
		return t, x.Fields
	case reflect.Type:
		if x.Kind() == reflect.Struct {
			fields := make([]TypeField, x.NumField())
			for j := range fields {
				fields[j] = fieldAt(x, j)
			}
			return t, fields
		}
	}
	return t, nil
}

func fieldByName(t Type, name string) (TypeField, bool) {
	if n, ok := t.(reflect.Type); ok {
		f, found := n.FieldByName(name)
		return TypeField{StructField: f, View: f.Type}, found
	}
	fieldCount(t) // Preserve the panic on non-struct types.
	return structFields.Lookup(t, name)
}

func visibleFields(t Type) []Slot {
	fieldCount(t)
	fields := structFields.Visible(t)
	out := make([]Slot, len(fields))
	for j, f := range fields {
		out[j] = structFieldSlot(f)
	}
	return out
}

// The call adapter always unpacks inputs then packs results. The linker
// verifies both steps, so signature queries need no second type table.
const (
	signatureInputs = iota
	signatureOutputs
)

func (t *DynamicType) parameters(side int) ReflectParams {
	if !t.hasView() || t.Invoke == nil {
		panic("reflect: expected a function type")
	}
	return t.Invoke.Operations[side].plan.(*ReflectStep).Signature
}

func sameSignature(x, y *DynamicType, same func(Type, Type) bool) bool {
	if !x.hasView() || !y.hasView() || x.Invoke == nil || y.Invoke == nil {
		return false
	}
	equal := func(a, b *DynamicType) bool { return same(a.View, b.View) }
	for side := range 2 {
		a, b := x.parameters(side), y.parameters(side)
		if (a.Variadic == nil) != (b.Variadic == nil) || !slices.EqualFunc(a.Params, b.Params, equal) {
			return false
		}
	}
	return true
}

func bindSignatureQueries(query func(string, any, NativeQueryFunc)) {
	bind := func(name string, side int, count func(reflect.Type) int, at func(reflect.Type, int) reflect.Type) {
		query("Num"+name, count, func(i *Instance, r []Slot) {
			t := r[0].X.(Type)
			if n, ok := t.(reflect.Type); ok {
				r[0] = Slot{I: count(n)}
			} else {
				r[0] = Slot{I: len(i.program.code.Reflected[t].parameters(side).Params)}
			}
		})
		query(name, at, func(i *Instance, r []Slot) {
			t, j := r[0].X.(Type), r[1].I
			if n, ok := t.(reflect.Type); ok {
				r[0] = Slot{X: at(n, j)}
			} else {
				r[0] = Slot{X: i.program.code.Reflected[t].parameters(side).Params[j].View}
			}
		})
	}
	bind("In", signatureInputs, reflect.Type.NumIn, reflect.Type.In)
	bind("Out", signatureOutputs, reflect.Type.NumOut, reflect.Type.Out)
	query("IsVariadic", reflect.Type.IsVariadic, func(i *Instance, r []Slot) {
		t := r[0].X.(Type)
		if n, ok := t.(reflect.Type); ok {
			r[0] = Slot{B: n.IsVariadic()}
		} else {
			r[0] = Slot{B: i.program.code.Reflected[t].parameters(signatureInputs).Variadic != nil}
		}
	})
}

func bindTypeRelations(query func(string, any, NativeQueryFunc)) {
	bind := func(name string, method any, match func(*Instance, Type, Type) bool) {
		query(name, method, func(i *Instance, r []Slot) {
			r[0] = Slot{B: match(i, r[0].X.(Type), r[1].X.(Type))}
		})
	}
	bind("AssignableTo", reflect.Type.AssignableTo, (*Instance).assignable)
	bind("ConvertibleTo", reflect.Type.ConvertibleTo, (*Instance).convertible)
	bind("Implements", reflect.Type.Implements, func(i *Instance, src, dst Type) bool {
		if typeKind(dst) != reflect.Interface {
			panic("reflect: Implements requires interface type")
		}
		return i.assignable(src, dst)
	})
}

func typeKind(t Type) reflect.Kind { return t.(interface{ Kind() reflect.Kind }).Kind() }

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
		for method := range y.Methods {
			if x == nil {
				return false
			}
			if _, ok := x.Methods[method]; !ok {
				return false
			}
		}
		return true
	}
	bothNamed := src.Name() != "" && dst.Name() != ""
	if !convert && bothNamed {
		return false
	}
	sk, dk := typeKind(src), typeKind(dst)
	if sk == dk {
		if sk == reflect.Chan && !bothNamed && x != nil && y != nil && y.Kind.accepts(x.Kind) && x.Elem == y.Elem {
			return true
		}
		// Only unnamed pointers can drop the names of their base types.
		if convert && sk == reflect.Pointer && src.Name() == "" && dst.Name() == "" {
			src, dst = elementView(src), elementView(dst)
		}
		return i.sameUnderlying(src, dst, convert)
	}
	if !convert {
		return false
	}
	if a := sliceArrayTarget(src, dst); a != nil {
		return elementView(src) == elementView(a)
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
	if typeKind(src) != typeKind(dst) {
		return false
	}
	same := func(a, b Type) bool {
		return a == b || ignoreTags && a.Name() == "" && b.Name() == "" && i.sameUnderlying(a, b, true)
	}
	x, y := i.program.code.Reflected[src], i.program.code.Reflected[dst]
	switch typeKind(src) {
	case reflect.Pointer, reflect.Slice:
		return same(elementView(src), elementView(dst))
	case reflect.Chan, reflect.Array:
		return x != nil && y != nil && x.Kind == y.Kind && same(x.Elem.View, y.Elem.View)
	case reflect.Map:
		return x != nil && y != nil && same(x.Elem.View, y.Elem.View) && same(x.MapKey.View, y.MapKey.View)
	case reflect.Struct:
		if fieldCount(src) != fieldCount(dst) {
			return false
		}
		for j := range fieldCount(src) {
			a, b := fieldAt(src, j), fieldAt(dst, j)
			if a.Name != b.Name || a.PkgPath != b.PkgPath || a.Anonymous != b.Anonymous ||
				!ignoreTags && a.Tag != b.Tag || !same(a.View, b.View) {
				return false
			}
		}
		return true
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

func sliceArrayTarget(src, t Type) Type {
	if typeKind(src) != reflect.Slice {
		return nil
	}
	if typeKind(t) == reflect.Pointer {
		t = elementView(t)
	}
	if typeKind(t) == reflect.Array {
		return t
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
	array = sliceArrayTarget(src, dst)
	return array, array == nil || v.length() >= i.arrayLength(array)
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
		x := v
		x.access = reflectx.Public
		out = reflected(i, t, x.argument(i, t))
	case array != nil && t != nil:
		// Share the VM cast for array snapshots, pointer aliases and nil.
		k := i.program.code.Reflected[array].Kind
		r := []Slot{{X: v.sequence().Interface()}}
		(&ArrayCast{Kind: k, Pointer: t.Kind == PointerKind}).bind()(r)
		out = reflected(i, t, r[0])
	case t != nil && (v.box != nil || !t.Native) && v.kind() == typeKind(dst):
		out = reflected(i, t, v.retype(t))
	default:
		n := v.read().Convert(i.conversionType(dst))
		if t != nil && !t.Native {
			out = reflected(i, t, nativeSlot(n, t.Kind))
		} else {
			out = v.nativeChild(n)
		}
	}
	out.access = v.access
	return out
}
