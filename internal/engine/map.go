package engine

import (
	"fmt"
	"hash/maphash"
	"math"
	"reflect"
	"slices"

	"github.com/goplus/ixgo2/internal/vm"
)

// Each component occupies one byte. Inspect composites only through
// cycle-checked references and record shapes: a map may name itself.
const mapBase Kind = 1 << 8

func (k Kind) IsMap() bool { return k >= mapBase && k < arrayBase }

func (k Kind) key() Kind { return k >> 8 }

func (k Kind) Elem() Kind { return k & 0xff }

func (k Kind) isScriptMap() bool {
	if !k.IsMap() {
		return false
	}
	key, elem := k.key(), k.Elem()
	return key.BoxedKey() && key != AnyKind ||
		elem != AnyKind && !elem.IsScalar()
}

func (k Kind) BoxedKey() bool {
	return k.IsInterface() || k == Structure || k == PointerKind || k == ArrayKind || k.IsArray() || k.IsChannel()
}

// Native values can be used as Go map keys directly. For a script key,
// preserve the original box for iteration, indexed by its comparable contents.
type scriptMap map[any]Slot

type keyEntry struct {
	key   *scriptBox
	value Slot
}

func entries(x any) scriptMap { m, _ := x.(scriptMap); return m }

func mapLength(m Slot) int {
	if Kind(m.I).IsMap() {
		return m.X.(liveMap).length()
	}
	return len(entries(m.X))
}

func mapKey(k int, key Slot) any {
	// A zero map does not carry a key kind. It must still hash interface
	// keys and panic for an invalid dynamic type, even in lookup or delete.
	if Kind(k).BoxedKey() || k == 0 {
		if x, ok := key.X.(*scriptBox); ok {
			if x.typ.Key == nil {
				panic(fmt.Errorf("runtime error: hash of unhashable type %s", x.typ.Name))
			}
			// Concrete keys share their layout across tag-only map conversions.
			// Only interface keys also compare the dynamic type.
			if !Kind(k).IsInterface() {
				return scriptKey{owner: x.owner, value: x.typ.Key(x.value)}
			}
		}
		return interfaceKey(key.X)
	}
	return Value{key, Kind(k)}.Interface()
}

func (m scriptMap) put(k int, raw, value Slot) {
	key := mapKey(k, raw)
	if len(m) >= MaxElements {
		if _, ok := m[key]; !ok {
			panic("map length exceeds limit")
		}
	}
	if original, ok := raw.X.(*scriptBox); ok {
		value = Slot{X: &keyEntry{original, value}}
	}
	m[key] = value
}

func mapValue(raw Slot) (*scriptBox, Slot) {
	if item, ok := raw.X.(*keyEntry); ok {
		return item.key, item.value
	}
	return nil, raw
}

// Export a typed snapshot only when a map crosses the public Go boundary.
func (v Value) mapSnapshot() any {
	if Kind(v.slot.I).IsMap() {
		return v.slot.X.(liveMap).snapshot()
	}
	typ := reflect.MapOf(v.k.key().NativeType(), v.k.Elem().NativeType())
	m := entries(v.slot.X)
	if m == nil {
		return reflect.Zero(typ).Interface()
	}
	out := reflect.MakeMapWithSize(typ, len(m))
	for k, value := range m {
		if original, v := mapValue(value); original != nil {
			// Preserve opaque script values, just as in []any. Never
			// expose the canonical comparison key or internal map entry.
			k, value = original, v
		}
		out.SetMapIndex(reflectAny(k), reflectAny(Value{value, v.k.Elem()}.Interface()))
	}
	return out.Interface()
}

func mapIterator(m Slot) Slot {
	if m.X == nil {
		m.X = scriptMap(nil)
	}
	return Slot{I: m.I, X: reflect.ValueOf(m.X).MapRange()}
}

// SetIterKey and SetIterValue write directly into the register. Reset the
// whole slot first so a reused register cannot retain an old reference.
func mapTarget(dst *Slot, k Kind) reflect.Value {
	switch k {
	case Integer:
		*dst = vm.Integer(0)
		return reflect.ValueOf(&dst.I).Elem()
	case Floating:
		*dst = vm.Number(0)
		return reflect.ValueOf(&dst.F).Elem()
	case Text:
		*dst = vm.Str("")
		return reflect.ValueOf(&dst.Text).Elem()
	case Boolean:
		*dst = vm.Boolean(false)
		return reflect.ValueOf(&dst.B).Elem()
	case AnyKind:
		*dst = Slot{}
		return reflect.ValueOf(&dst.X).Elem()
	}
	panic("unexpected map storage")
}

func mapNext(iter Slot, out []Slot) {
	it := iter.X.(*reflect.MapIter)
	out[0].B = it.Next()
	if !out[0].B || len(out) == 1 {
		return
	}
	k := Kind(iter.I)
	if k.IsMap() {
		mapTarget(&out[1], k.key()).SetIterKey(it)
		if len(out) == 3 {
			mapTarget(&out[2], k.Elem()).SetIterValue(it)
		}
		return
	}
	var original *scriptBox
	if len(out) == 3 || k.BoxedKey() {
		// A key-only iteration may need the stored entry to recover the
		// original boxed key. In that case borrow the key register as scratch.
		dst := &out[len(out)-1]
		reflect.ValueOf(dst).Elem().SetIterValue(it)
		original, *dst = mapValue(*dst)
	}
	if original != nil {
		if k.IsInterface() {
			out[1] = Slot{X: original}
		} else {
			out[1] = original.typ.copy(original.value)
		}
		return
	}
	mapTarget(&out[1], AnyKind).SetIterKey(it)
	switch {
	case k.IsInterface():
		return
	case k == ArrayKind:
		// The map kind holds one byte per component. For a native array
		// recover the exact length and element type from the saved key.
		v := reflect.ValueOf(out[1].X)
		a := reflect.MakeSlice(reflect.SliceOf(v.Type().Elem()), v.Len(), v.Len())
		reflect.Copy(a, v)
		out[1] = Slot{X: a.Interface()}
	default:
		out[1], _ = assertValue(out[1].X, k)
	}
}

func makeMapStorage(storage Reg, size int) Slot {
	if size > MaxElements {
		panic("map capacity exceeds limit")
	}
	if k := Kind(storage); k.IsMap() {
		return Slot{I: int(storage), X: k.mapLayout().make(size)}
	}
	return Slot{I: int(storage), X: make(scriptMap, size)}
}

// Record fields retain order and type. The zero kind denotes a blank
// field. An array of records needs one layout, regardless of its length.
type KeyField struct {
	Kind   Kind
	Fields []KeyField
}

// Nested arrays store the precise inner kind alongside its field layout.
func (k Kind) keyElement(fields []KeyField) (Kind, []KeyField) {
	if k.ArrayElem() == ArrayKind {
		return fields[0].Kind, fields[0].Fields
	}
	return k.ArrayElem(), fields
}

func (k Kind) BindKey(fields []KeyField) func(Slot) any {
	switch {
	case k.ArrayElem().IsInterface():
		return func(v Slot) any { return arrayKey(readStorage(v).X.([]any), interfaceKey) }
	case k.SlotArray():
		elem, fields := k.keyElement(fields)
		key := elem.BindKey(fields)
		return func(v Slot) any { return arrayKey(readStorage(v).X.([]Slot), key) }
	case k == Structure:
		projections := make([]func(Fields) any, 0, len(fields))
		for i, f := range fields {
			if f.Kind != Void {
				key := f.Kind.BindKey(f.Fields)
				projections = append(projections, func(r Fields) any { return key(readStorage(r[i])) })
			}
		}
		project := recordKey(projections)
		return func(v Slot) any { return project(v.X.(Fields)) }
	}
	return simpleKey(k)
}

func (k Kind) validKey(fields []KeyField) bool {
	if k == Structure || k.RecordArray() {
		if k.ArrayElem() == ArrayKind && (len(fields) != 1 || !fields[0].Kind.IsArray()) {
			return false
		}
		if len(fields) >= math.MaxUint16 || k.RecordArray() && !k.validArray() {
			return false
		}
		for _, f := range fields {
			if f.Kind == Void && len(f.Fields) == 0 {
				continue
			}
			if !f.Kind.validKey(f.Fields) {
				return false
			}
		}
		return true
	}
	if len(fields) != 0 {
		return false
	}
	if k.IsArray() {
		return k.validArray() && k.ArrayElem() != Callable
	}
	return k.IsScalar() || k.IsAddress() || k.IsInterface() || k.IsChannel() || k == ReflectValueKind
}

// A register may have unrelated inactive fields. Project only typed data.
func simpleKey(k Kind) func(Slot) any {
	switch {
	case k.IsAddress():
		return func(v Slot) any { return pointerKey(v) }
	case k == ReflectValueKind || k.ScriptChannel() || k == ReferenceKind:
		return func(v Slot) any { return v.X }
	case k.IsInterface():
		return func(v Slot) any { return interfaceKey(readStorage(v).X) }
	default:
		return func(v Slot) any { return Value{v, k}.Interface() }
	}
}

// Balanced pairs keep field order without a linear-depth hash for wide records.
func recordKey(fields []func(Fields) any) func(Fields) any {
	switch len(fields) {
	case 0:
		return func(Fields) any { return nil }
	case 1:
		return fields[0]
	}
	mid := len(fields) / 2
	a, b := recordKey(fields[:mid]), recordKey(fields[mid:])
	return func(r Fields) any { return [2]any{a(r), b(r)} }
}

// Equality uses the same layout as a map key, including blank fields.
type EqualPlan struct {
	Dst, Left, Right Reg
	Kind             Kind
	Fields           []KeyField
	Equal            bool
}

func (p *EqualPlan) valid(n int) bool {
	return int(max(p.Dst, p.Left, p.Right)) < n && (p.Kind == Structure || p.Kind.ScriptArray()) && p.Kind.validKey(p.Fields)
}

// Read live fields at the comparison point. An addressable array is
// already read through its backing storage by arrayElements.
func (r Fields) comparisonField(i int) *Slot {
	field := &r[i]
	if field.Kind == viewKind {
		return comparisonView(field)
	}
	return field
}

func comparisonView(field *Slot) *Slot {
	if _, array := field.X.(arrayView); array {
		return field
	}
	value := readStorage(*field)
	return &value
}

// Compare fields in declaration order without materializing a pair of
// composite map keys. Only inspect the active field of each register.
func (k Kind) bindEqual(fields []KeyField) func(*Slot, *Slot) bool {
	switch k.StorageKind() {
	case Integer:
		return func(a, b *Slot) bool { return a.I == b.I }
	case Floating:
		return func(a, b *Slot) bool { return a.F == b.F }
	case Boolean:
		return func(a, b *Slot) bool { return a.B == b.B }
	case Text:
		return func(a, b *Slot) bool { return a.Text == b.Text }
	case Complex128Kind:
		return func(a, b *Slot) bool { return readComplex(a) == readComplex(b) }
	case Structure:
		checks := make([]func(*Slot, *Slot) bool, len(fields))
		for i, f := range fields {
			if f.Kind != Void {
				checks[i] = f.Kind.bindEqual(f.Fields)
			}
		}
		return func(a, b *Slot) bool {
			x, y := a.X.(Fields), b.X.(Fields)
			for i, check := range checks {
				if check != nil && !check(x.comparisonField(i), y.comparisonField(i)) {
					return false
				}
			}
			return true
		}
	}
	switch {
	case k.ArrayElem().IsInterface():
		return func(a, b *Slot) bool {
			return slices.EqualFunc(arrayElements(a, OpArrayRead).([]any), arrayElements(b, OpArrayRead).([]any), interfaceEqual)
		}
	case k.SlotArray():
		elem, fields := k.keyElement(fields)
		eq := elem.bindEqual(fields)
		return func(a, b *Slot) bool {
			x, y := arrayElements(a, OpArrayRead).([]Slot), arrayElements(b, OpArrayRead).([]Slot)
			for i := range x {
				if !eq(&x[i], &y[i]) {
					return false
				}
			}
			return true
		}
	case k.IsArray():
		return func(a, b *Slot) bool {
			return equalArrays(arrayElements(a, OpArrayRead), arrayElements(b, OpArrayRead))
		}
	case k.IsInterface():
		return func(a, b *Slot) bool { return interfaceEqual(readStorage(*a).X, readStorage(*b).X) }
	}
	key := simpleKey(k)
	return func(a, b *Slot) bool { return key(*a) == key(*b) }
}

func (p *EqualPlan) bind() func([]Slot) {
	equal := p.Kind.bindEqual(p.Fields)
	return func(r []Slot) {
		r[p.Dst].B = equal(&r[p.Left], &r[p.Right]) == p.Equal
	}
}

// Snapshot on writes so assigning a Hash preserves two independent streams.
func hashWrite[T any](write func(*maphash.Hash, Slot)) LibraryAdapter {
	return libraryFunc[func(any, T) any](func(r []Slot, d, x, y Reg) {
		h := r[x].X.(maphash.Hash)
		write(&h, r[y])
		r[d] = Slot{X: h}
	})
}

func hashSeed(v Slot) maphash.Seed {
	s, _ := v.X.(maphash.Seed)
	return s
}

// Hash composites by the same key the VM uses for lookup, never by their
// transient register storage or by the address of the interface box.
func hashKey(v Slot) any { return mapKey(int(AnyKind), v) }

var hashAdapters = map[string]LibraryAdapter{
	"makeSeed": libraryFunc[func() any](func(r []Slot, d, _, _ Reg) { r[d] = Slot{X: maphash.MakeSeed()} }),
	"start": libraryFunc[func(any) any](func(r []Slot, d, x, _ Reg) {
		var h maphash.Hash
		h.SetSeed(hashSeed(r[x]))
		r[d] = Slot{X: h}
	}),
	"seed": libraryFunc[func(any) any](func(r []Slot, d, x, _ Reg) {
		h := r[x].X.(maphash.Hash)
		r[d] = Slot{X: h.Seed()}
	}),
	"bytes": libraryFunc[func(any, []byte) uint64](func(r []Slot, d, x, y Reg) {
		r[d] = Slot{I: int(maphash.Bytes(hashSeed(r[x]), sliceOf[byte](r[y].X)))}
	}),
	"stringHash": libraryFunc[func(any, string) uint64](func(r []Slot, d, x, y Reg) {
		r[d] = Slot{I: int(maphash.String(hashSeed(r[x]), r[y].Text))}
	}),
	"writeByte":   hashWrite[byte](func(h *maphash.Hash, s Slot) { h.WriteByte(byte(s.I)) }),
	"write":       hashWrite[[]byte](func(h *maphash.Hash, s Slot) { h.Write(sliceOf[byte](s.X)) }),
	"writeString": hashWrite[string](func(h *maphash.Hash, s Slot) { h.WriteString(s.Text) }),
	"sum64": libraryFunc[func(any) uint64](func(r []Slot, d, x, _ Reg) {
		h := r[x].X.(maphash.Hash)
		r[d] = Slot{I: int(h.Sum64())}
	}),
	"sum": libraryFunc[func(any, []byte) []byte](func(r []Slot, d, x, y Reg) {
		h := r[x].X.(maphash.Hash)
		r[d] = Slot{X: h.Sum(sliceOf[byte](r[y].X))}
	}),
	"hashValue": libraryFunc[func(any, any) uint64](func(r []Slot, d, x, y Reg) {
		r[d] = Slot{I: int(maphash.Comparable(hashSeed(r[x]), hashKey(r[y])))}
	}),
	"writeComparable": hashWrite[any](func(h *maphash.Hash, s Slot) { maphash.WriteComparable(h, hashKey(s)) }),
}
