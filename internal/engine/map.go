package engine

import (
	"math"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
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

type MapScalar = storage.MapScalar

var mapLayouts = [...][Text + 1]storage.MapLayout{
	Integer:  mapElements[int](),
	Floating: mapElements[float64](),
	Boolean:  mapElements[bool](),
	Text:     mapElements[string](),
}

func mapElements[K MapScalar]() [Text + 1]storage.MapLayout {
	return [...]storage.MapLayout{
		0:        storage.MapOf[K, any](),
		Integer:  storage.MapOf[K, int](),
		Floating: storage.MapOf[K, float64](),
		Boolean:  storage.MapOf[K, bool](),
		Text:     storage.MapOf[K, string](),
	}
}

// Only a complete scalar map tag identifies a native layout. Column zero
// stores interface values because the scalar kinds start at one.
func (k Kind) mapLayout() *storage.MapLayout {
	if !k.IsMap() {
		return nil
	}
	elem := k.Elem()
	if elem == AnyKind {
		elem = 0
	}
	return &mapLayouts[k.key()][elem]
}

// Native values can be used as Go map keys directly. For a script key,
// preserve the original box for iteration, indexed by its comparable contents.
type scriptMap map[any]Slot

type keyEntry struct {
	key   *scriptBox
	value Slot
}

func entries(x any) scriptMap { m, _ := x.(scriptMap); return m }

func makeMapStorage(kind Reg, size int) Slot {
	if size > MaxElements {
		panic("map capacity exceeds limit")
	}
	if layout := Kind(kind).mapLayout(); layout != nil {
		return Slot{I: int(kind), X: layout.Make(size)}
	}
	return Slot{I: int(kind), X: make(scriptMap, size)}
}

func mapLength(m Slot) int {
	if layout := Kind(m.I).mapLayout(); layout != nil {
		return layout.Len(m.X)
	}
	return len(entries(m.X))
}

func mapKey(k int, key Slot) any {
	// A zero map does not carry a key kind. It must still hash interface
	// keys and panic for an invalid dynamic type, even in lookup or delete.
	if Kind(k).BoxedKey() || k == 0 {
		if x, ok := key.X.(*scriptBox); ok {
			if x.typ.Key == nil {
				panic(runtimeFault("runtime error: hash of unhashable type " + x.typ.Name))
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

// Hash composites by the same key the VM uses for lookup, never by their
// transient register storage or by the address of the interface box.
func hashKey(v Slot) any { return mapKey(int(AnyKind), v) }

func mapLookup(m, key Slot) (Slot, bool) {
	if layout := Kind(m.I).mapLayout(); layout != nil {
		return layout.Lookup(m.X, key)
	}
	raw, ok := entries(m.X)[mapKey(m.I, key)]
	unpackEntry(&raw)
	return raw, ok
}

func mapPut(m, raw, value Slot) {
	if layout := Kind(m.I).mapLayout(); layout != nil {
		layout.Put(m.X, raw, value)
		return
	}
	key := mapKey(m.I, raw)
	if original, ok := raw.X.(*scriptBox); ok {
		value = Slot{X: &keyEntry{original, value}}
	}
	storage.MapPut(entries(m.X), key, value)
}

func mapDelete(m, key Slot) {
	if layout := Kind(m.I).mapLayout(); layout != nil {
		layout.Delete(m.X, key)
		return
	}
	delete(entries(m.X), mapKey(m.I, key))
}

func mapClear(m Slot) {
	if layout := Kind(m.I).mapLayout(); layout != nil {
		layout.Clear(m.X)
		return
	}
	clear(entries(m.X))
}

// Only a boxed key wraps the value. All other entries are already in slot form.
func unpackEntry(raw *Slot) *scriptBox {
	if item, ok := raw.X.(*keyEntry); ok {
		*raw = item.value
		return item.key
	}
	return nil
}

// Export a typed snapshot only when a map crosses the public Go boundary.
func (v Value) mapSnapshot() any {
	if layout := Kind(v.slot.I).mapLayout(); layout != nil {
		return layout.Snapshot(v.slot.X)
	}
	typ := reflect.MapOf(v.k.key().NativeType(), v.k.Elem().NativeType())
	m := entries(v.slot.X)
	if m == nil {
		return reflect.Zero(typ).Interface()
	}
	out := reflect.MakeMapWithSize(typ, len(m))
	for k, value := range m {
		if original := unpackEntry(&value); original != nil {
			// Preserve opaque script values, just as in []any. Never
			// expose the canonical comparison key or internal map entry.
			k = original
		}
		out.SetMapIndex(reflectAny(k), reflectAny(Value{value, v.k.Elem()}.Interface()))
	}
	return out.Interface()
}

// Each entry executes Next, False and Jump. The final failed Next executes
// False and Zero instead, giving both paths the same fixed cost.
const mapRangeOverhead = 3

// mapRangeEnd matches the compiler's Next, False, body, Jump, Zero loop.
// Keep the end PC only in execution code so a short slice can resume normally.
func mapRangeEnd(code []Instruction, start int) Reg {
	if start+1 >= len(code) {
		return 0
	}
	iter := code[start-1].D
	next, branch := code[start], code[start+1]
	end := int(branch.D)
	if next.Op != OpMapNext || next.A != iter || next.D <= iter && iter-next.D <= next.B ||
		branch.Op != vm.False || branch.A != next.D || end < start+mapRangeOverhead || end >= len(code) ||
		code[end-1].Op != vm.Jump || int(code[end-1].D) != start ||
		code[end].Op != vm.Zero || code[end].D != iter ||
		!plan.RegisterLoop(code[:end-1], start+2, iter) {
		return 0
	}
	return branch.D
}

// Require the full loop plus the terminating Next, False and Zero to fit
// before multiplying. Only the executed instructions consume budget.
func runMapRange(code []Instruction, r []Slot, pc, left *int) bool {
	start := *pc
	in := code[start-1]
	end := int(in.B)
	m := r[in.A]
	layout := Kind(m.I).mapLayout()
	if *left < mapRangeOverhead || layout == nil {
		return false
	}
	count, cost := layout.Len(m.X), end-start
	if count > (*left-mapRangeOverhead)/cost {
		return false
	}
	*left = layout.Range(m.X, r, code[:end-1], start, *left-mapRangeOverhead*(count+1))
	r[in.D] = Slot{}
	*pc = end + 1
	return true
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

// Bind the current output window on each step. Calls in the loop can move
// the register stack before the cursor resumes.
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
	if len(out) == 3 || k.BoxedKey() {
		// A key-only iteration may need the stored entry to recover the
		// original boxed key. In that case borrow the key register as scratch.
		dst := &out[len(out)-1]
		reflect.ValueOf(dst).Elem().SetIterValue(it)
		if original := unpackEntry(dst); original != nil {
			if k.IsInterface() {
				out[1] = Slot{X: original}
			} else {
				out[1] = original.typ.copy(original.value)
			}
			return
		}
	}
	reflect.ValueOf(&out[1].X).Elem().SetIterKey(it)
	switch {
	case k.IsInterface():
		out[1] = Slot{X: out[1].X}
	case k.IsScalar():
		// Script map keys already have their declared type. Handle the common
		// scalar layouts directly and share width conversion with native calls.
		switch key := out[1].X.(type) {
		case int:
			out[1] = vm.Integer(key)
		case float64:
			out[1] = vm.Number(key)
		case bool:
			out[1] = vm.Boolean(key)
		case string:
			out[1] = vm.Str(key)
		default:
			out[1] = scalarSlot(reflect.ValueOf(key))
		}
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
		return func(v Slot) any { return arrayKey(storage.Read(v).X.([]any), interfaceKey) }
	case k.SlotArray():
		elem, fields := k.keyElement(fields)
		key := elem.BindKey(fields)
		return func(v Slot) any { return arrayKey(storage.Read(v).X.([]Slot), key) }
	case k == Structure:
		projections := make([]func(Fields) any, 0, len(fields))
		for i, f := range fields {
			if f.Kind != Void {
				key := f.Kind.BindKey(f.Fields)
				projections = append(projections, func(r Fields) any { return key(storage.Read(r[i])) })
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
		return func(v Slot) any { return interfaceKey(storage.Read(v).X) }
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

// Records with a common numeric layout need no per-field call table.
// Keep live views and IEEE comparison semantics, including signed zero.
func numericRecordEqual(fields []KeyField) func(*Slot, *Slot) bool {
	if len(fields) == 0 {
		return nil
	}
	kind := fields[0].Kind.StorageKind()
	if kind != Integer && kind != Floating {
		return nil
	}
	for _, f := range fields[1:] {
		if f.Kind.StorageKind() != kind {
			return nil
		}
	}
	n := len(fields)
	if n <= 4 {
		if kind == Floating {
			switch n {
			case 1:
				return func(a, b *Slot) bool {
					x, y := a.X.(Fields), b.X.(Fields)
					return x.ComparisonField(0).F == y.ComparisonField(0).F
				}
			case 2:
				return func(a, b *Slot) bool {
					x, y := a.X.(Fields), b.X.(Fields)
					return x.ComparisonField(0).F == y.ComparisonField(0).F && x.ComparisonField(1).F == y.ComparisonField(1).F
				}
			case 3:
				return func(a, b *Slot) bool {
					x, y := a.X.(Fields), b.X.(Fields)
					return x.ComparisonField(0).F == y.ComparisonField(0).F && x.ComparisonField(1).F == y.ComparisonField(1).F && x.ComparisonField(2).F == y.ComparisonField(2).F
				}
			case 4:
				return func(a, b *Slot) bool {
					x, y := a.X.(Fields), b.X.(Fields)
					return x.ComparisonField(0).F == y.ComparisonField(0).F && x.ComparisonField(1).F == y.ComparisonField(1).F && x.ComparisonField(2).F == y.ComparisonField(2).F && x.ComparisonField(3).F == y.ComparisonField(3).F
				}
			}
		}
		switch n {
		case 1:
			return func(a, b *Slot) bool {
				x, y := a.X.(Fields), b.X.(Fields)
				return x.ComparisonField(0).I == y.ComparisonField(0).I
			}
		case 2:
			return func(a, b *Slot) bool {
				x, y := a.X.(Fields), b.X.(Fields)
				return x.ComparisonField(0).I == y.ComparisonField(0).I && x.ComparisonField(1).I == y.ComparisonField(1).I
			}
		case 3:
			return func(a, b *Slot) bool {
				x, y := a.X.(Fields), b.X.(Fields)
				return x.ComparisonField(0).I == y.ComparisonField(0).I && x.ComparisonField(1).I == y.ComparisonField(1).I && x.ComparisonField(2).I == y.ComparisonField(2).I
			}
		case 4:
			return func(a, b *Slot) bool {
				x, y := a.X.(Fields), b.X.(Fields)
				return x.ComparisonField(0).I == y.ComparisonField(0).I && x.ComparisonField(1).I == y.ComparisonField(1).I && x.ComparisonField(2).I == y.ComparisonField(2).I && x.ComparisonField(3).I == y.ComparisonField(3).I
			}
		}
	}
	return func(a, b *Slot) bool {
		x, y := a.X.(Fields), b.X.(Fields)
		for i := range n {
			left, right := x.ComparisonField(i), y.ComparisonField(i)
			if kind == Floating {
				if left.F != right.F {
					return false
				}
			} else if left.I != right.I {
				return false
			}
		}
		return true
	}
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
		if fast := numericRecordEqual(fields); fast != nil {
			return fast
		}
		checks := make([]func(*Slot, *Slot) bool, len(fields))
		for i, f := range fields {
			if f.Kind != Void {
				checks[i] = f.Kind.bindEqual(f.Fields)
			}
		}
		return func(a, b *Slot) bool {
			x, y := a.X.(Fields), b.X.(Fields)
			for i, check := range checks {
				if check != nil && !check(x.ComparisonField(i), y.ComparisonField(i)) {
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
		equal := k.ArrayElem().ArrayOps().equal
		return func(a, b *Slot) bool {
			return equal(arrayElements(a, OpArrayRead), arrayElements(b, OpArrayRead))
		}
	case k.IsInterface():
		return func(a, b *Slot) bool { return interfaceEqual(storage.Read(*a).X, storage.Read(*b).X) }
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

// A balanced key retains element order and comparison short-circuiting.
func arrayKey[T any](a []T, key func(T) any) any {
	switch len(a) {
	case 0:
		return nil
	case 1:
		return key(a[0])
	}
	mid := len(a) / 2
	return [2]any{arrayKey(a[:mid], key), arrayKey(a[mid:], key)}
}
