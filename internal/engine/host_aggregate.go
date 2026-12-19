package engine

import (
	"errors"
	"maps"
	"reflect"

	"github.com/goplus/ixgo2/internal/engine/storage"
	hostabi "github.com/goplus/ixgo2/internal/host"
	"github.com/goplus/ixgo2/internal/reflectx"
	"github.com/goplus/ixgo2/internal/vm"
)

// Recover the declared element types before reading values. Empty containers
// have no exemplar, and package names are not part of the slot layout.
type DataView struct {
	adapt    func(any) (any, bool, error)
	visiting map[any]bool
	readOnly bool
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
		return b.Typ, nil
	}
	if k.IsScalar() || k == AnyKind {
		return k.NativeType(), nil
	}
	if d.active[t] {
		return nil, unsupportedData(t)
	}
	if d.active == nil {
		d.active = make(map[*DynamicType]bool)
	}
	d.active[t] = true
	defer delete(d.active, t)
	if t.hasView() {
		switch {
		case k == Structure:
			return d.structLayout(t)
		case t.Elem != nil && (k.IsArray() || k.IsSlice() || k.IsMap()):
			elem, err := d.Layout(t.Elem)
			if err != nil {
				return nil, err
			}
			switch {
			case k.IsArray():
				return reflect.ArrayOf(k.ArrayLen(), elem), nil
			case k.IsSlice():
				return reflect.SliceOf(elem), nil
			case t.MapKey != nil && t.MapKey.Kind.IsScalar():
				key, err := d.plainLayout(t.MapKey)
				if err != nil {
					return nil, err
				}
				return reflect.MapOf(key, elem), nil
			}
		}
	}
	if typ := k.NativeType(); typ != nil {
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
			return nil, errors.New("ixgo2: invalid script value")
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
			return nil, errors.New("ixgo2: cyclic data")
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
		return reflect.Value{}, errors.New("ixgo2: cyclic data")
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
		fields := raw.X.(Fields)
		if len(fields) != len(t.Fields) {
			break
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
	case k.IsArray():
		out := reflect.New(typ).Elem()
		return out, d.fill(t, raw, out)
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

// Fill a fresh native container or refresh the same one after a script
// callback. A host may still hold references to its elements.
func (d *DataView) fill(t *DynamicType, raw Slot, out reflect.Value) error {
	elemType := out.Type().Elem()
	k := t.Kind
	if k.IsMap() {
		out.Clear()
		iter := mapIterator(raw)
		var entry [3]Slot
		for mapNext(iter, entry[:]); entry[0].B; mapNext(iter, entry[:]) {
			key := reflect.ValueOf(Value{entry[1], t.MapKey.Kind}.Interface()).Convert(out.Type().Key())
			v, err := d.value(t.Elem, entry[2], elemType)
			if err != nil {
				return err
			}
			out.SetMapIndex(key, v)
		}
		return nil
	}
	src := reflect.ValueOf(raw.X)
	for j := range src.Len() {
		var elem Slot
		if k.SlotArray() || k.slotSlice() {
			elem = storage.Read(raw.X.([]Slot)[j])
		} else if t.Elem.Kind == AnyKind {
			elem = Slot{X: src.Index(j).Interface()}
		} else if elemType == reflect.TypeFor[any]() && t.Elem.Kind.IsScalar() {
			elem = scalarSlot(src.Index(j))
		} else {
			out.Index(j).Set(src.Index(j).Convert(elemType))
			continue
		}
		v, err := d.value(t.Elem, elem, elemType)
		if err != nil {
			return err
		}
		out.Index(j).Set(v)
	}
	return nil
}

// Reuse the original script storage when a host kept the same nested
// slice or map. Each borrowed backing store is updated exactly once.
func (n *nativeValues) fromNative(t *DynamicType, v reflect.Value) Slot {
	if t.Kind.IsSlice() || t.Kind.IsMap() {
		if c, ok := n.Original(v); ok {
			return c.Meta.slot(c.Source)
		}
	}
	return n.decode(t, v)
}

func (n *nativeValues) decode(t *DynamicType, v reflect.Value) Slot {
	k := t.Kind
	if k.IsSlice() && v.IsNil() {
		return Slot{}
	}
	switch {
	case k == AnyKind && !v.IsNil():
		return Slot{X: n.restore(v.Interface())}
	case k == Structure:
		r := make(Fields, len(t.Fields))
		projected := v.NumField() != len(r)
		index := 0
		for j, child := range t.Fields {
			if projected && !reflectx.FieldAt(t.View, j).IsExported() {
				r[j] = child.Kind.ZeroSlot(child.Shape)
				continue
			}
			r[j] = n.fromNative(child, v.Field(index))
			index++
		}
		return Slot{X: r}
	case k.SlotArray() || k.slotSlice():
		if v.Len() > MaxElements {
			panic("slice length exceeds limit")
		}
		if k.RecordSequence() {
			t.elementLayout().CheckCapacity(v.Len())
		}
		data := make([]Slot, v.Len())
		for i := range data {
			data[i] = n.fromNative(t.Elem, v.Index(i))
		}
		return Slot{X: data}
	case k.IsMap() && v.Type() != k.NativeType():
		if v.IsNil() {
			return Slot{}
		}
		out := makeMapStorage(k.MapStorage(), v.Len())
		it := v.MapRange()
		for it.Next() {
			key := scalarSlot(it.Key())
			val := n.fromNative(t.Elem, it.Value())
			if m, ok := out.X.(liveMap); ok {
				m.put(key, val)
			} else {
				entries(out.X).put(out.I, key, val)
			}
		}
		return out
	case (k.IsSlice() || k.IsArray()) && v.Type() != k.NativeType():
		data := reflect.MakeSlice(reflect.TypeOf(k.Sequence().zero), v.Len(), v.Len())
		for i := range v.Len() {
			data.Index(i).Set(v.Index(i).Convert(data.Type().Elem()))
		}
		return Slot{X: data.Interface()}
	}
	return nativeSlot(v, k)
}

// Prepare the same storage on the initial call and on callback reentry.
func (n *nativeValues) fillStores() error {
	for _, c := range n.Stores {
		if c.Meta.typ != nil {
			d := DataView{owner: c.Meta.owner, borrow: n}
			if err := d.fill(c.Meta.typ, c.Meta.slot(c.Source), c.Native); err != nil {
				return err
			}
			continue
		}
		dst := c.Native.Interface().([]any)
		for j, item := range c.Source.Interface().([]any) {
			x := hostAny(&Slot{X: item})
			if b, ok := x.(*scriptBox); ok && b.initialized() && b.typ.Kind.IsSlice() {
				v, err := n.argument(b)
				if err != nil {
					return err
				}
				x = v
			}
			dst[j] = x
		}
	}
	return nil
}

// Copy back into existing storage, so another script alias sees the edits.
func (n *nativeValues) writeBack(c hostabi.Pair[borrowedType]) {
	if c.Meta.typ == nil {
		src := c.Source.Interface().([]any)
		for j, v := range c.Native.Interface().([]any) {
			src[j] = c.Meta.owner.boxNative(n.restore(v))
		}
		return
	}
	raw := n.decode(c.Meta.typ, c.Native)
	if c.Meta.typ.Kind.IsSlice() {
		if c.Meta.typ.Kind.slotSlice() {
			storage.Assign(c.Source.Interface().([]Slot), raw.X.([]Slot))
		} else {
			reflect.Copy(c.Source, reflect.ValueOf(raw.X))
		}
		return
	}
	c.Source.Clear()
	it := reflect.ValueOf(raw.X).MapRange()
	for it.Next() {
		c.Source.SetMapIndex(it.Key(), it.Value())
	}
}

// Slices nested in an interface must return with their script type as well
// as their backing storage, so that later assertions and writes still work.
func (n *nativeValues) restore(x any) any {
	v := reflect.ValueOf(x)
	if v.Kind() == reflect.Slice {
		if view, ok := n.Original(v); ok {
			if view.Meta.typ != nil && view.Meta.owner != nil {
				return view.Meta.typ.box(view.Meta.owner, view.Meta.slot(view.Source)).X
			}
			if view.Meta.typ == nil {
				return view.Source.Interface()
			}
		}
	}
	return x
}

// Scalar and scalar-to-any maps use a Go map as their only backing store.
// The complete kind distinguishes them from maps with boxed
// keys or non-scalar values, where the map-make operand records just the key kind.
func (k Kind) ScalarMap() bool {
	return k.key() >= Integer && k.key() <= Text &&
		(k.Elem() >= Integer && k.Elem() <= Text || k.Elem() == AnyKind)
}

func (k Kind) MapStorage() Reg {
	if k.ScalarMap() {
		return Reg(k)
	}
	return Reg(k.key())
}

type MapScalar interface{ int | float64 | bool | string }

type hostMapLayout struct {
	typ  reflect.Type
	make func(int) any
	bind func(any) adapter
}

var mapLayouts = [...][Text + 1]hostMapLayout{
	Integer:  mapElements[int](),
	Floating: mapElements[float64](),
	Boolean:  mapElements[bool](),
	Text:     mapElements[string](),
}

var anyMapLayouts = [...]hostMapLayout{
	Integer:  mapBinding[int, any](),
	Floating: mapBinding[float64, any](),
	Boolean:  mapBinding[bool, any](),
	Text:     mapBinding[string, any](),
}

func mapElements[K MapScalar]() [Text + 1]hostMapLayout {
	return [...]hostMapLayout{
		Integer:  mapBinding[K, int](),
		Floating: mapBinding[K, float64](),
		Boolean:  mapBinding[K, bool](),
		Text:     mapBinding[K, string](),
	}
}

func (k Kind) mapLayout() hostMapLayout {
	if k.Elem() == AnyKind {
		return anyMapLayouts[k.key()]
	}
	return mapLayouts[k.key()][k.Elem()]
}

func mapBinding[K MapScalar, V any]() hostMapLayout {
	return hostMapLayout{
		typ:  reflect.TypeFor[sharedMap[K, V]](),
		make: func(n int) any { return make(sharedMap[K, V], n) },
		bind: func(x any) adapter {
			switch f := x.(type) {
			case func(map[K]V) int:
				return func(r []Slot, d, a, _ Reg) { r[d].I = f(sharedEntries[K, V](r[a].X)) }
			case func(map[K]V):
				return func(r []Slot, _, a, _ Reg) { f(sharedEntries[K, V](r[a].X)) }
			}
			return nil
		},
	}
}

func sharedEntries[K MapScalar, V any](x any) map[K]V {
	if x == nil {
		return nil
	}
	return x.(sharedMap[K, V])
}

type liveMap interface {
	lookup(Slot) (Slot, bool)
	put(Slot, Slot)
	remove(Slot)
	length() int
	reset()
	snapshot() any
}

type sharedMap[K MapScalar, V any] map[K]V

func unpackMapScalar[T MapScalar](v Slot) T {
	var z T
	switch any(z).(type) {
	case int:
		return any(v.I).(T)
	case float64:
		return any(v.F).(T)
	case bool:
		return any(v.B).(T)
	case string:
		return any(v.Text).(T)
	}
	panic("invalid map scalar")
}

func unpackMapValue[T any](v Slot) T {
	var z T
	switch any(&z).(type) {
	case *int:
		return any(v.I).(T)
	case *float64:
		return any(v.F).(T)
	case *bool:
		return any(v.B).(T)
	case *string:
		return any(v.Text).(T)
	case *any:
		if v.X == nil {
			return z
		}
		return any(v.X).(T)
	}
	panic("invalid map value")
}

func packMapValue[T any](v T) Slot {
	switch any(&v).(type) {
	case *int:
		return vm.Integer(any(v).(int))
	case *float64:
		return vm.Number(any(v).(float64))
	case *bool:
		return vm.Boolean(any(v).(bool))
	case *string:
		return vm.Str(any(v).(string))
	case *any:
		return Slot{X: any(v)}
	}
	panic("invalid map value")
}

func (m sharedMap[K, V]) lookup(raw Slot) (Slot, bool) {
	v, ok := m[unpackMapScalar[K](raw)]
	return packMapValue(v), ok
}

func (m sharedMap[K, V]) put(raw, value Slot) {
	k := unpackMapScalar[K](raw)
	if len(m) >= MaxElements {
		if _, ok := m[k]; !ok {
			panic("map length exceeds limit")
		}
	}
	m[k] = unpackMapValue[V](value)
}
func (m sharedMap[K, V]) remove(raw Slot) { delete(m, unpackMapScalar[K](raw)) }
func (m sharedMap[K, V]) length() int     { return len(m) }
func (m sharedMap[K, V]) reset()          { clear(m) }
func (m sharedMap[K, V]) snapshot() any   { return maps.Clone(map[K]V(m)) }

func hostMapKind[K MapScalar, V any]() Kind {
	key := hostScalar(reflect.TypeFor[K]())
	vt := reflect.TypeFor[V]()
	if vt == reflect.TypeFor[any]() {
		return key<<8 | AnyKind
	}
	if hostabi.Shared(vt) {
		return key<<8 | hostScalar(vt)
	}
	panic("ixgo2: unsupported host map value " + vt.String())
}

// MapValue shares a scalar or scalar-to-any map with a script, preserving nil and mutations.
func MapValue[K MapScalar, V any](m map[K]V) Value {
	k := hostMapKind[K, V]()
	if m == nil {
		return Value{k: k}
	}
	return Value{Slot{I: int(k), X: sharedMap[K, V](m)}, k}
}

// MapFromValue returns the live shared map. Value.Interface returns a
// snapshot instead. The key and element types must match the script map.
func MapFromValue[K MapScalar, V any](v Value) map[K]V {
	v.check(hostMapKind[K, V]())
	return sharedEntries[K, V](v.slot.X)
}
