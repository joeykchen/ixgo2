package engine

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

var (
	errInvalidScriptValue = errors.New("ixgo2: invalid script value")
	errCyclicData         = errors.New("ixgo2: cyclic data")
)

func NativeValue(x any, adapt func(any) (any, bool, error)) (any, error) {
	return (&DataView{readOnly: true, adapt: adapt}).unbox(x)
}

func NativeStruct(sample any, named func(path, name string, underlying reflect.Type) reflect.Type) (reflect.Type, func(any) any, error) {
	typ := reflect.TypeOf(sample)
	var owner *Instance
	var t *DynamicType
	if b, ok := sample.(*scriptBox); ok {
		if !b.initialized() || b.typ.Kind != Structure {
			return nil, nil, nil
		}
		owner, t = b.owner, b.currentType()
		d := DataView{owner: owner, public: make(map[*DynamicType]reflect.Type), named: named}
		var err error
		if typ, err = d.Layout(t); err != nil {
			return nil, nil, err
		}
	}
	if typ == nil || typ.Kind() != reflect.Struct {
		return nil, nil, nil
	}
	return typ, func(v any) any {
		if reflect.TypeOf(v) != typ {
			panic(fmt.Errorf("ixgo2: expected %v, got %T", typ, v))
		}
		if t == nil {
			return v
		}
		return &scriptBox{owner, t, new(nativeValues).decode(t, reflect.ValueOf(v))}
	}, nil
}

func unsupportedData(t *DynamicType) error {
	return fmt.Errorf("ixgo2: cannot represent %s as native data", t.Name)
}

// Recover the declared element types before reading values. Empty containers
// have no exemplar, and package names are not part of the slot layout.
type DataView struct {
	adapt    func(any) (any, bool, error)
	visiting map[any]bool
	readOnly bool
	display  bool // fmt shows nested pointers as addresses and admits comparable record keys.
	borrow   *nativeValues
	owner    *Instance
	active   map[*DynamicType]bool
	// A public projection can omit private fields because it only decodes
	// into fresh values. A borrowed value must round-trip every field.
	public map[*DynamicType]reflect.Type
	named  hostabi.TypeResolver
}

func (d *DataView) Layout(t *DynamicType) (reflect.Type, error) {
	if d.readOnly && t.Kind == PointerKind || d.adapt != nil && len(t.Methods) > 0 && !t.Kind.IsInterface() {
		return reflect.TypeFor[any](), nil
	}
	return d.plainLayout(t)
}

func (d *DataView) plainLayout(t *DynamicType) (reflect.Type, error) {
	k := t.Kind
	if b := d.owner.registeredType(t); b != nil {
		if b.wrapped() && !d.readOnly {
			// Borrowing would write the Go fields back into a single payload.
			return nil, unsupportedData(t)
		}
		return b.Typ, nil
	}
	if k.IsScalar() || k == AnyKind {
		return k.NativeType(), nil
	}
	sequence := k.IsArray() || k.IsSlice()
	container := sequence || k.IsMap()
	if !t.hasView() || k != Structure && (!container || t.Elem == nil) {
		return nativeLayout(t)
	}
	// Scalar sequences cannot cycle. Maps can also recurse through record keys.
	if !sequence || !t.Elem.Kind.IsScalar() {
		if d.active[t] {
			return nil, unsupportedData(t)
		}
		if d.active == nil {
			d.active = make(map[*DynamicType]bool)
		}
		d.active[t] = true
		defer delete(d.active, t)
	}
	if k == Structure {
		return d.structLayout(t)
	}
	elem, err := d.Layout(t.Elem)
	if err != nil {
		return nil, err
	}
	switch {
	case k.IsArray():
		return reflect.ArrayOf(k.ArrayLen(), elem), nil
	case k.IsSlice():
		return reflect.SliceOf(elem), nil
	case t.MapKey != nil && (t.MapKey.Kind.IsScalar() || d.display && t.MapKey.Kind == Structure):
		key, err := d.plainLayout(t.MapKey)
		if err != nil {
			return nil, err
		}
		if !key.Comparable() {
			return nil, unsupportedData(t)
		}
		return reflect.MapOf(key, elem), nil
	}
	return nativeLayout(t)
}

func nativeLayout(t *DynamicType) (reflect.Type, error) {
	if typ := t.Kind.NativeType(); typ != nil {
		return typ, nil
	}
	return nil, unsupportedData(t)
}

func (d *DataView) structLayout(t *DynamicType) (reflect.Type, error) {
	if t.Shape != nil && len(t.Fields) != len(t.Shape.Zero) {
		return nil, unsupportedData(t)
	}
	if typ := d.public[t]; typ != nil {
		return typ, nil
	}
	fields := make([]reflect.StructField, 0, len(t.Fields))
	for j, child := range t.Fields {
		f := reflectx.FieldAt(t.View, j)
		if f.Anonymous {
			return nil, unsupportedData(t)
		}
		if !f.IsExported() {
			if d.public == nil {
				return nil, unsupportedData(t)
			}
			continue
		}
		typ, err := d.Layout(child)
		if err != nil {
			return nil, err
		}
		fields = append(fields, reflect.StructField{Name: f.Name, Tag: f.Tag, Type: typ})
	}
	var typ reflect.Type
	if d.named != nil && t.View.Name() != "" {
		var err error
		typ, err = (hostabi.BindingTypes{StructType: d.named}).Resolve(t.View.PkgPath(), t.View.Name(), nil, fields)
		if err != nil {
			return nil, err
		}
	}
	if typ == nil {
		typ = reflect.StructOf(fields)
	}
	if d.public != nil {
		d.public[t] = typ
	}
	return typ, nil
}

// Native containers with interface elements can still hold script boxes.
// Project them for encoders without changing the caller's storage.
func (d *DataView) unbox(x any) (any, error) {
	switch v := x.(type) {
	case *scriptBox:
		if !v.initialized() || d.owner != nil && v.owner != d.owner {
			return nil, errInvalidScriptValue
		}
		d.owner = v.owner
		if !d.visit(v) {
			return nil, unsupportedData(v.typ)
		}
		defer delete(d.visiting, v)
		return d.read(v.typ, v.value)
	case []any:
		if !d.readOnly || v == nil {
			return v, nil
		}
		id := hostabi.Key(reflect.ValueOf(v), reflect.TypeOf(v))
		if !d.visit(id) {
			return nil, errCyclicData
		}
		defer delete(d.visiting, id)
		out := make([]any, len(v))
		for j, x := range v {
			y, err := d.unbox(x)
			if err != nil {
				return nil, err
			}
			out[j] = y
		}
		return out, nil
	}
	if src := reflect.ValueOf(x); d.readOnly && src.Kind() == reflect.Map {
		v, err := d.readMap(src)
		if err != nil {
			return nil, err
		}
		return v.Interface(), nil
	}
	return x, nil
}

func (d *DataView) readMap(src reflect.Value) (reflect.Value, error) {
	typ := src.Type()
	if typ.Elem() != reflect.TypeFor[any]() || src.Len() == 0 {
		return src, nil
	}
	id := hostabi.Key(src, typ)
	if !d.visit(id) {
		return reflect.Value{}, errCyclicData
	}
	defer delete(d.visiting, id)
	out := reflect.MakeMapWithSize(typ, src.Len())
	for it := src.MapRange(); it.Next(); {
		v, err := d.unbox(it.Value().Interface())
		if err != nil {
			return reflect.Value{}, err
		}
		out.SetMapIndex(it.Key(), reflectAny(v))
	}
	return out, nil
}

func (d *DataView) visit(key any) bool {
	if d.visiting == nil {
		d.visiting = make(map[any]bool)
	}
	if d.visiting[key] {
		return false
	}
	d.visiting[key] = true
	return true
}

func (d *DataView) indirect(t *DynamicType, raw Slot) (reflect.Value, error) {
	if raw.X == nil && raw.I == 0 {
		return reflectAny(nil), nil
	}
	if !t.hasView() || t.Elem == nil {
		return reflect.Value{}, unsupportedData(t)
	}
	if d.adapt != nil && len(t.Methods) > 0 {
		if v, ok, err := d.adapt(t.box(d.owner, raw).X); ok || err != nil {
			return reflectAny(v), err
		}
	}
	cell := stableCell(raw)
	if cell == nil {
		raw.X = elementPointer(raw.X)
		if raw.I == 0 && reflect.TypeOf(raw.X) == reflect.TypeOf(t.NilPointer) {
			return reflectAny(raw.X), nil
		}
		return reflect.Value{}, unsupportedData(t)
	}
	if !d.visit(cell) {
		return reflect.Value{}, unsupportedData(t)
	}
	defer delete(d.visiting, cell)
	v, err := d.read(t.Elem, storage.Read(*cell))
	return reflectAny(v), err
}

func (d *DataView) read(t *DynamicType, raw Slot) (any, error) {
	typ, err := d.Layout(t)
	if err != nil {
		return nil, err
	}
	val, err := d.value(t, raw, typ)
	if err != nil {
		return nil, err
	}
	return val.Interface(), nil
}

func (d *DataView) value(t *DynamicType, raw Slot, typ reflect.Type) (reflect.Value, error) {
	k := t.Kind
	if k == PointerKind && d.display {
		return reflect.ValueOf(printedValue{pointerText(raw)}), nil
	}
	if k == PointerKind && d.readOnly {
		return d.indirect(t, raw)
	}
	if k != AnyKind && typ == reflect.TypeFor[any]() && d.adapt != nil {
		v, ok, err := d.adapt(t.box(d.owner, raw).X)
		if ok || err != nil {
			return reflectAny(v), err
		}
		typ, err = d.plainLayout(t)
		if err != nil {
			return reflect.Value{}, err
		}
	}
	if k == AnyKind || k == AnySlice && d.readOnly {
		x := hostAny(&raw)
		if k == AnySlice {
			x = sliceOf[any](raw.X)
		}
		v, err := d.unbox(x)
		return reflectAny(v), err
	}
	if raw.X != nil && (k.IsSlice() || k.IsMap()) && d.borrow != nil {
		if prior, ok := d.borrow.Lookup(reflect.ValueOf(raw.X), typ); ok {
			return prior, nil
		}
	}
	if base := k.NativeType(); base != nil && (k.IsScalar() || base == typ) {
		if k.IsMap() {
			m := nativeMap(raw, typ)
			if d.readOnly {
				return d.readMap(m)
			}
			return m, nil
		}
		return reflect.ValueOf(Value{raw, k}.Interface()).Convert(typ), nil
	}
	if raw.X == nil {
		return reflect.Zero(typ), nil
	}
	switch {
	case k == Structure:
		if b := d.owner.registeredType(t); b.wrapped() {
			return reflect.ValueOf(b.convert(raw, k)), nil
		}
		return d.readStruct(t, raw, typ)
	case k.IsArray():
		out := reflect.New(typ).Elem()
		return out, d.fillSequence(t, raw, out)
	case k.IsMap() || k.IsSlice():
		src := reflect.ValueOf(raw.X)
		if src.IsNil() {
			return reflect.Zero(typ), nil
		}
		var out reflect.Value
		if k.IsMap() {
			out = reflect.MakeMapWithSize(typ, mapLength(raw))
		} else {
			out = reflect.MakeSlice(typ, src.Len(), src.Len())
		}
		if err := d.fill(t, raw, out); err != nil {
			return reflect.Value{}, err
		}
		if d.borrow != nil {
			d.borrow.Add(src, out, borrowedType{d.owner, t, raw.I})
		}
		return out, nil
	}
	return reflect.Value{}, unsupportedData(t)
}

func (d *DataView) readStruct(t *DynamicType, raw Slot, typ reflect.Type) (reflect.Value, error) {
	fields, ok := raw.X.(Fields)
	if !ok || typ.Kind() != reflect.Struct || len(fields) != len(t.Fields) || typ.NumField() != len(t.Fields) {
		return reflect.Value{}, unsupportedData(t)
	}
	out := reflect.New(typ).Elem()
	for j, child := range t.Fields {
		v, err := d.value(child, storage.Read(fields[j]), typ.Field(j).Type)
		if err != nil {
			return reflect.Value{}, err
		}
		out.Field(j).Set(v)
	}
	return out, nil
}

// Fill a fresh native container or refresh the same one after a script
// callback. A host may still hold references to its elements.
func (d *DataView) fill(t *DynamicType, raw Slot, out reflect.Value) error {
	if t.Kind.IsMap() {
		return d.fillMap(t, raw, out)
	}
	return d.fillSequence(t, raw, out)
}

func (d *DataView) fillMap(t *DynamicType, raw Slot, out reflect.Value) error {
	out.Clear()
	iter := mapIterator(raw)
	var entry [3]Slot
	for mapNext(iter, entry[:]); entry[0].B; mapNext(iter, entry[:]) {
		key, err := d.value(t.MapKey, entry[1], out.Type().Key())
		if err != nil {
			return err
		}
		v, err := d.value(t.Elem, entry[2], out.Type().Elem())
		if err != nil {
			return err
		}
		out.SetMapIndex(key, v)
	}
	return nil
}

func (d *DataView) fillSequence(t *DynamicType, raw Slot, out reflect.Value) error {
	elemType := out.Type().Elem()
	k := t.Kind
	src := reflect.ValueOf(raw.X)
	if src.Kind() != reflect.Array && src.Kind() != reflect.Slice {
		return unsupportedData(t)
	}
	if k.IsArray() && src.Len() != out.Len() {
		return unsupportedData(t)
	}
	slots := k.SlotArray() || k.slotSlice()
	adapt := elemType == reflect.TypeFor[any]() && t.Elem.Kind.IsScalar()
	if !slots && !adapt && t.Elem.Kind != AnyKind {
		hostabi.CopyElements(out, src)
		return nil
	}
	for j := range src.Len() {
		var elem Slot
		switch {
		case slots:
			elem = storage.Read(raw.X.([]Slot)[j])
		case adapt:
			elem = scalarSlot(src.Index(j))
		default:
			elem = Slot{X: src.Index(j).Interface()}
		}
		v, err := d.value(t.Elem, elem, elemType)
		if err != nil {
			return err
		}
		out.Index(j).Set(v)
	}
	return nil
}
