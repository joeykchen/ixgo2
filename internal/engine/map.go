package engine

import (
	"math"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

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
	// Checking the full shifted key rejects array tags with matching low bytes.
	key, elem := k.key(), k.Elem()
	return key >= Integer && key <= Text && (elem >= Integer && elem <= Text || elem == AnyKind)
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
	if !k.ScalarMap() {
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

func mapStorage(m Slot) (*storage.MapLayout, scriptMap) {
	if layout := Kind(m.I).mapLayout(); layout != nil {
		return layout, nil
	}
	return nil, entries(m.X)
}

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
	layout, fallback := mapStorage(m)
	if layout != nil {
		return layout.Len(m.X)
	}
	return len(fallback)
}

func boxedMapKey(kind Kind, key Slot) any {
	if x, ok := key.X.(*scriptBox); ok {
		if x.typ.Key == nil {
			panic(runtimeFault("runtime error: hash of unhashable type " + x.typ.Name))
		}
		// Concrete keys share their layout across tag-only map conversions.
		if !kind.IsInterface() {
			return scriptKey{owner: x.owner, value: x.typ.Key(x.value)}
		}
	}
	return interfaceKey(key.X)
}

func mapKey(k int, key Slot) any {
	// A zero map does not carry a key kind. It must still hash interface
	// keys and panic for an invalid dynamic type, even in lookup or delete.
	kind := Kind(k)
	if kind.BoxedKey() || k == 0 {
		return boxedMapKey(kind, key)
	}
	return Value{key, kind}.Interface()
}

// Hash composites by the same key the VM uses for lookup, never by their
// transient register storage or by the address of the interface box.
func hashKey(v Slot) any { return mapKey(int(AnyKind), v) }

func mapLookup(m, key Slot) (Slot, bool) {
	layout, fallback := mapStorage(m)
	if layout != nil {
		return layout.Lookup(m.X, key)
	}
	raw, ok := fallback[mapKey(m.I, key)]
	unpackEntry(&raw)
	return raw, ok
}

func mapPut(m, raw, value Slot) {
	layout, fallback := mapStorage(m)
	if layout != nil {
		layout.Put(m.X, raw, value)
		return
	}
	key := mapKey(m.I, raw)
	if original, ok := raw.X.(*scriptBox); ok {
		value = Slot{X: &keyEntry{original, value}}
	}
	storage.MapPut(fallback, key, value)
}

func mapDelete(m, key Slot) {
	layout, fallback := mapStorage(m)
	if layout != nil {
		layout.Delete(m.X, key)
		return
	}
	delete(fallback, mapKey(m.I, key))
}

func mapClear(m Slot) {
	layout, fallback := mapStorage(m)
	if layout != nil {
		layout.Clear(m.X)
		return
	}
	clear(fallback)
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
	layout, m := mapStorage(v.slot)
	if layout != nil {
		return layout.Snapshot(v.slot.X)
	}
	typ := reflect.MapOf(v.k.key().NativeType(), v.k.Elem().NativeType())
	if m == nil {
		return reflect.Zero(typ).Interface()
	}
	out := reflect.MakeMapWithSize(typ, len(m))
	m.fillSnapshot(out, v.k.Elem())
	return out.Interface()
}

func (m scriptMap) fillSnapshot(out reflect.Value, elem Kind) {
	for k, value := range m {
		if original := unpackEntry(&value); original != nil {
			// Preserve opaque script values, just as in []any. Never
			// expose the canonical comparison key or internal map entry.
			k = original
		}
		out.SetMapIndex(reflectAny(k), reflectAny(Value{value, elem}.Interface()))
	}
}

// SetIterKey and SetIterValue need a typed address. Consume each
// temporary before reading the next key or value.
type mapCursor struct {
	reflect.MapIter
	next   *mapCursor
	text   string
	number float64
	flag   bool
}

// Only detached cursors enter this cache. Keep independent workers on
// separate cache lines. Eight cursors can survive idle garbage collections.
var mapIters [8]struct {
	idle atomic.Pointer[mapCursor]
	_    [120]byte
}

// swapMapIter takes an idle cursor when given nil, or returns a detached
// one to an empty slot. Remember the last hit to avoid contending on slot 0.
func (s *funcState) swapMapIter(it *mapCursor) *mapCursor {
	// Prefer overflow only after a return found every permanent slot full.
	const overflow = uint8(len(mapIters))
	if s.mapIterHint == overflow {
		if old := overflowMapIter(it); it != nil || old != nil {
			return old
		}
	}
	for offset := range mapIters {
		index := (int(s.mapIterHint) + offset) % len(mapIters)
		idle := &mapIters[index].idle
		old := idle.Load()
		if (old == nil) != (it == nil) && idle.CompareAndSwap(old, it) {
			s.mapIterHint = uint8(index)
			return old
		}
	}
	if s.mapIterHint == overflow {
		// Both caches missed. Try the permanent slots first on return.
		s.mapIterHint = 0
		return nil
	}
	if it != nil {
		s.mapIterHint = overflow
	}
	return overflowMapIter(it)
}

// The pool may drop excess cursors after a burst. Avoid its per-P allocation
// on cold misses until at least one cursor has overflowed the fixed slots.
var mapIterOverflow struct {
	active  atomic.Bool
	partial sync.Pool
	full    sync.Pool
}

// A small continuing workload can revive a partial list after a burst.
// Keep the number of cached cursors per checkout bounded.
const mapIterBatchSize = 16

type mapIterBatch struct {
	head *mapCursor
	n    int
}

// Keep one partial list per checkout. Only full lists enter the shared
// overflow queue, so returning a burst rarely grows its backing storage.
func overflowMapIter(it *mapCursor) *mapCursor {
	p := &mapIterOverflow
	active := p.active.Load()
	if it == nil && !active {
		return nil
	}
	var b *mapIterBatch
	switch v := p.partial.Get().(type) {
	case *mapIterBatch:
		b = v
	case *mapCursor:
		if it == nil {
			return v
		}
		b = &mapIterBatch{head: v, n: 1}
	default:
		// A single overflow needs no batch header.
		if it != nil {
			p.partial.Put(it)
			if !active {
				p.active.Store(true)
			}
			return nil
		}
		b = new(mapIterBatch)
	}
	var out *mapCursor
	if it != nil {
		b.push(it)
	} else {
		out = b.pop()
	}
	p.partial.Put(b)
	return out
}

func (b *mapIterBatch) push(it *mapCursor) {
	if b.n == mapIterBatchSize {
		mapIterOverflow.full.Put(b.head)
		*b = mapIterBatch{}
	}
	it.next = b.head
	b.head = it
	b.n++
}

func (b *mapIterBatch) pop() *mapCursor {
	if b.head == nil {
		b.head, _ = mapIterOverflow.full.Get().(*mapCursor)
		if b.head == nil {
			return nil
		}
		b.n = mapIterBatchSize
	}
	out := b.head
	b.head, out.next = out.next, nil
	b.n--
	return out
}

// Capture the input fields before writing the destination, which may alias it.
func startMapIter(dst *Slot, tag int, x any, cache *funcState) {
	var it *mapCursor
	if cache != nil {
		it = cache.swapMapIter(nil)
	}
	if it == nil {
		it = new(mapCursor)
	}
	if x == nil {
		x = scriptMap(nil)
	}
	it.Reset(reflect.ValueOf(x))
	*dst = Slot{I: tag, X: it}
}

// A suspended loop owns its cursor until Zero, even after the last Next.
func (s *funcState) finishMapIter(x any) {
	if it, ok := x.(*mapCursor); ok {
		*it = mapCursor{}
		s.swapMapIter(it)
	}
}

func mapIterator(m Slot) (cursor Slot) {
	startMapIter(&cursor, m.I, m.X, nil)
	return
}

// SetIterKey and SetIterValue write directly into the register. Reset the
// whole slot first so a reused register cannot retain an old reference.
func setIterValue(dst *Slot, it *reflect.MapIter) {
	reflect.ValueOf(dst).Elem().SetIterValue(it)
}

func (it *mapCursor) target(dst *Slot, k Kind) reflect.Value {
	switch k {
	case Integer:
		*dst = vm.Integer(0)
		return reflect.ValueOf(&dst.I).Elem()
	case Floating:
		*dst = vm.Number(0)
		return reflect.ValueOf(&it.number).Elem()
	case Text:
		*dst = vm.Str("")
		return reflect.ValueOf(&it.text).Elem()
	case Boolean:
		*dst = vm.Boolean(false)
		return reflect.ValueOf(&it.flag).Elem()
	case AnyKind:
		*dst = Slot{}
		return reflect.ValueOf(&dst.X).Elem()
	}
	panic("unexpected map storage")
}

func (it *mapCursor) commit(dst *Slot) {
	switch dst.Kind() {
	case vm.TextKind:
		dst.PutText(it.text)
	case vm.FloatKind:
		dst.PutFloat(it.number)
	case vm.BoolKind:
		dst.PutBool(it.flag)
	}
}

// Bind the current output window on each step. Calls in the loop can move
// the register stack before the cursor resumes.
func mapNext(iter Slot, out []Slot) {
	cursor := iter.X.(*mapCursor)
	it := &cursor.MapIter
	out[0].PutBool(it.Next())
	if !out[0].Bool() || len(out) == 1 {
		return
	}
	k := Kind(iter.I)
	if k.IsMap() {
		cursor.target(&out[1], k.key()).SetIterKey(it)
		cursor.commit(&out[1])
		if len(out) == 3 {
			cursor.target(&out[2], k.Elem()).SetIterValue(it)
			cursor.commit(&out[2])
		}
		return
	}
	if len(out) == 3 || k.BoxedKey() {
		// A key-only iteration may need the stored entry to recover the
		// original boxed key. In that case borrow the key register as scratch.
		dst := &out[len(out)-1]
		setIterValue(dst, it)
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
		// Script map keys already have their declared type. Share width
		// conversion with native calls.
		out[1] = scalarSlot(reflect.ValueOf(out[1].X))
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
		return func(v Slot) any { return compositeKey(storage.Read(v).X.([]any), interfaceKey) }
	case k.SlotArray():
		elem, fields := k.keyElement(fields)
		key := elem.BindKey(fields)
		return func(v Slot) any { return compositeKey(storage.Read(v).X.([]Slot), key) }
	case k == Structure:
		return recordKey(fields)
	}
	return simpleKey(k)
}

func validKeyFields(fields []KeyField) bool {
	for _, f := range fields {
		if !validKeyField(f) {
			return false
		}
	}
	return true
}

func validKeyField(f KeyField) bool {
	return f.Kind == Void && len(f.Fields) == 0 || f.Kind.validKey(f.Fields)
}

func (k Kind) validKey(fields []KeyField) bool {
	if k == Structure || k.RecordArray() {
		if k.ArrayElem() == ArrayKind && (len(fields) != 1 || !fields[0].Kind.IsArray()) {
			return false
		}
		if len(fields) >= math.MaxUint16 || k.RecordArray() && !k.validArray() {
			return false
		}
		return validKeyFields(fields)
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

// Keep the plan proportional to the non-blank fields, even in sparse records.
func recordKey(fields []KeyField) func(Slot) any {
	n := 0
	for i := range fields {
		if fields[i].Kind != Void {
			n++
		}
	}
	if n == 0 {
		return func(v Slot) any {
			_ = v.X.(Fields)
			return nil
		}
	}

	type projection struct {
		index uint16
		kind  Kind
		key   func(Slot) any // Scalars need only their kind.
	}
	plan := make([]projection, 0, n)
	for i, f := range fields {
		if f.Kind == Void {
			continue
		}
		p := projection{index: uint16(i), kind: f.Kind}
		if !f.Kind.IsScalar() {
			p.key = f.Kind.BindKey(f.Fields)
		}
		plan = append(plan, p)
	}

	return func(v Slot) any {
		r := v.X.(Fields)
		project := func(p projection) any {
			field := storage.Read(r[p.index])
			if p.key == nil {
				return Value{field, p.kind}.Interface()
			}
			return p.key(field)
		}
		if len(plan) == 1 {
			return project(plan[0])
		}
		return compositeKey(plan, project)
	}
}

// Equality uses the same layout as a map key, including blank fields.
type EqualPlan struct {
	Dst, Left, Right Reg
	Kind             Kind
	Fields           []KeyField
	Equal            bool
}

func (p *EqualPlan) valid(n int) bool {
	return validRegisterSet(n, p.Dst, p.Left, p.Right) && (p.Kind == Structure || p.Kind.ScriptArray()) && p.Kind.validKey(p.Fields)
}

// Records with a common numeric layout need no per-field call table.
// Keep live views and IEEE comparison semantics, including signed zero.
func (k Kind) numericRecordEqual(fields []KeyField) func(*Slot, *Slot) bool {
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
	width, floating := len(fields), kind == Floating
	if k.IsArray() {
		return func(a, b *Slot) bool { return storage.EqualNumericRecordArrays(a, b, width, floating) }
	}
	return storage.BindNumericRecordEqual(width, floating)
}

type scalarRecordField struct {
	index int
	kind  Kind
}

func scalarRecordValue(fields Fields, index int) Slot {
	field := &fields[index]
	if field.Kind() == storage.ViewKind {
		return storage.Read(*field)
	}
	return *field
}

// Scalar record fields can share one compact comparison loop. Keep the
// field kind beside its index so mixed records avoid one closure per field.
func scalarRecordEqual(fields []KeyField) func(*Slot, *Slot) bool {
	plan := make([]scalarRecordField, 0, len(fields))
	for i, f := range fields {
		if f.Kind == Void {
			continue
		}
		kind := f.Kind.StorageKind()
		switch kind {
		case Integer, Floating, Boolean, Text, Complex128Kind:
			if len(f.Fields) != 0 {
				return nil
			}
			plan = append(plan, scalarRecordField{index: i, kind: kind})
		default:
			return nil
		}
	}
	return func(a, b *Slot) bool {
		x, y := a.X.(Fields), b.X.(Fields)
		for _, field := range plan {
			left := scalarRecordValue(x, field.index)
			right := scalarRecordValue(y, field.index)
			switch field.kind {
			case Integer:
				if left.I != right.I {
					return false
				}
			case Floating:
				if left.Float() != right.Float() {
					return false
				}
			case Boolean:
				if left.Bool() != right.Bool() {
					return false
				}
			case Text:
				if left.Text() != right.Text() {
					return false
				}
			case Complex128Kind:
				if left.Complex() != right.Complex() {
					return false
				}
			}
		}
		return true
	}
}

// Compare fields in declaration order without materializing a pair of
// composite map keys. Only inspect the active field of each register.
func (k Kind) bindEqual(fields []KeyField) func(*Slot, *Slot) bool {
	if k == Structure || k.ArrayElem() == Structure {
		if equal := k.numericRecordEqual(fields); equal != nil {
			return equal
		}
		if k == Structure {
			if equal := scalarRecordEqual(fields); equal != nil {
				return equal
			}
		}
	}
	switch k.StorageKind() {
	case Integer:
		return func(a, b *Slot) bool { return a.I == b.I }
	case Floating:
		return func(a, b *Slot) bool { return a.Float() == b.Float() }
	case Boolean:
		return func(a, b *Slot) bool { return a.Bool() == b.Bool() }
	case Text:
		return func(a, b *Slot) bool { return a.Text() == b.Text() }
	case Complex128Kind:
		return func(a, b *Slot) bool { return a.Complex() == b.Complex() }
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
		r[p.Dst].PutBool(equal(&r[p.Left], &r[p.Right]) == p.Equal)
	}
}

// A balanced key retains element order and comparison short-circuiting.
func compositeKey[T any](a []T, key func(T) any) any {
	switch len(a) {
	case 0:
		return nil
	case 1:
		return key(a[0])
	case 2:
		return [2]any{key(a[0]), key(a[1])}
	}
	mid := len(a) / 2
	return [2]any{compositeKey(a[:mid], key), compositeKey(a[mid:], key)}
}
