package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

func (q *querySet) bindSequences() {
	q.function("reflect.Swapper", reflect.Swapper, func(i *Instance, r []Slot) {
		swap := i.valueOf(r[0].X).swapper()
		r[0] = Slot{X: adapter(func(r []Slot, _, x, y Reg) { swap(r[x].I, r[y].I) })}
	})
	q.function("reflect.MakeSlice", reflect.MakeSlice, func(i *Instance, r []Slot) {
		r[0] = i.reflectSlice(r[0].X.(Type), r[1].I, r[2].I).slot()
	})
	q.function("reflect.Copy", reflect.Copy, func(_ *Instance, r []Slot) {
		r[0] = Slot{I: exportedView(r[0]).copyFrom(exportedView(r[1]))}
	})
	q.function("reflect.Append", reflect.Append, func(_ *Instance, r []Slot) {
		r[0] = exportedView(r[0]).appendValues(sliceOf[Slot](r[1].X)).slot()
	})
	q.function("reflect.AppendSlice", reflect.AppendSlice, func(_ *Instance, r []Slot) {
		r[0] = exportedView(r[0]).appendSlice(exportedView(r[1])).slot()
	})
	q.method("Slice", reflect.Value.Slice, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).slice(r[1].I, r[2].I, nil).slot()
	})
	q.method("Slice3", reflect.Value.Slice3, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).slice(r[1].I, r[2].I, &r[3].I).slot()
	})
	q.readValue("Bytes", reflect.Value.Bytes, func(v valueView) Slot { return Slot{X: v.sequence().Bytes()} })
	q.method("Index", reflect.Value.Index, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		r[0] = v.index(r[1].I).slot()
	})
}

func checkReflectedSize(t Type, n int) {
	if reflectx.Kind(t) != reflect.Slice {
		panic("reflect: expected a slice")
	}
	elem := reflectx.Elem(t)
	if n < 0 || n > SliceLimit(elem == reflect.TypeFor[byte]()) {
		panic("slice length exceeds limit")
	}
	if e, ok := elem.(reflect.Type); ok && (e.Kind() == reflect.Array || e.Kind() == reflect.Struct) {
		checkCompositeSize(n, e.Size())
	}
}

// Use the same layout and assignment rules as the built-in make and
// append. Nested arrays occupy one field in the element template.
func (t *DynamicType) elementLayout() storage.Layout {
	elem := t.Elem
	if !elem.Kind.IsArray() {
		return elem.Shape.layout(Structure)
	}
	slots := 1 + elem.Shape.ArraySlots(elem.Kind.ArrayLen())
	return storage.NewLayout(elem.Kind.ZeroSlot(elem.Shape), slots)
}

func (i *Instance) reflectSlice(typ Type, n, capacity int) valueView {
	checkReflectedSize(typ, capacity)
	if n < 0 || n > capacity {
		panic("reflect.MakeSlice: invalid slice length")
	}
	t := i.program.code.Reflected[typ]
	if t == nil || t.Native {
		return valueView{owner: i, native: reflect.MakeSlice(typ.(reflect.Type), n, capacity)}
	}
	var data any
	if t.Kind.RecordSequence() {
		data = t.elementLayout().Make(n, capacity)
	} else {
		data = reflect.MakeSlice(reflect.TypeOf(t.Kind.Sequence().zero), n, capacity).Interface()
	}
	return reflected(i, t, Slot{X: data})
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
	return v.inheritAccess(child)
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

func (v valueView) usesSlots() bool {
	return v.box != nil && (v.box.typ.Kind.SlotArray() || v.box.typ.Kind.slotSlice())
}

func (v valueView) sequenceSlots() []Slot {
	return v.slots(v.sequence())
}

func (v valueView) slots(a reflect.Value) []Slot {
	if !v.usesSlots() {
		panic("reflect: expected script sequence")
	}
	return a.Interface().([]Slot)
}

// Slice only the header. An addressable array first exposes its backing
// storage, so later assignments to the array remain visible in the slice.
func (v valueView) slice(lo, hi int, limit *int) valueView {
	if v.box != nil && v.kind() == reflect.Array && v.address == nil {
		panic("reflect.Value.Slice: slice of unaddressable array")
	}
	a := v.sequence()
	if limit == nil {
		a = a.Slice(lo, hi)
	} else {
		a = a.Slice3(lo, hi, *limit)
	}
	if v.box == nil {
		return v.nativeChild(a)
	}
	i, t := v.box.owner, v.box.typ
	var data Slot
	if t.Kind == Text {
		data.Text = a.String()
	} else {
		if t.Kind.IsArray() {
			t = i.program.code.Reflected[SliceViewOf(t.Elem.View)]
		}
		data.X = a.Interface()
	}
	return v.inheritAccess(reflected(i, t, data))
}

func (v valueView) copyFrom(src valueView) int {
	if src.kind() != reflect.String && reflectx.Elem(v.typ()) != reflectx.Elem(src.typ()) {
		panic("reflect.Copy: different element types")
	}
	if v.kind() == reflect.Array && !v.canSet() {
		panic("reflect.Copy: unaddressable destination")
	}
	if !v.usesSlots() && !src.usesSlots() {
		return reflect.Copy(v.sequence(), src.sequence())
	}
	return storage.CopyRecords(v.sequenceSlots(), src.sequenceSlots())
}

func (v valueView) appendValues(args []Slot) valueView {
	dst := v.sequence()
	checkReflectedSize(v.typ(), dst.Len()+len(args))
	if x := v.box; x != nil && x.typ.Elem != nil {
		items := x.typ.packSequence(x.owner, x.typ.Elem, args)
		if v.usesSlots() {
			return v.appendSlots(dst, items.([]Slot))
		}
		return v.withSlice(reflect.AppendSlice(dst, reflect.ValueOf(items)))
	}
	a := make([]reflect.Value, len(args))
	for j, x := range args {
		a[j] = exportedView(x).nativeArgument()
	}
	return v.withSlice(reflect.Append(dst, a...))
}

func (v valueView) appendSlice(src valueView) valueView {
	if src.kind() != reflect.Slice || reflectx.Elem(v.typ()) != reflectx.Elem(src.typ()) {
		panic("reflect.AppendSlice: incompatible slices")
	}
	dst, s := v.sequence(), src.sequence()
	checkReflectedSize(v.typ(), dst.Len()+s.Len())
	if v.usesSlots() {
		return v.appendSlots(dst, storage.Snapshot(src.slots(s)))
	}
	return v.withSlice(reflect.AppendSlice(dst, s))
}

func (v valueView) withSlice(s reflect.Value) valueView {
	if v.box == nil {
		return v.nativeChild(s)
	}
	return reflected(v.box.owner, v.box.typ, Slot{X: s.Interface()})
}

func (v valueView) appendSlots(dst reflect.Value, raw []Slot) valueView {
	a := dst.Interface().([]Slot)
	t := v.box.typ
	if t.Kind.RecordSequence() {
		a = t.elementLayout().Append(a, raw)
	} else {
		a = append(a, raw...)
	}
	return reflected(v.box.owner, t, Slot{X: a})
}

// A swap assigns values in place so an outstanding pointer to a field
// still denotes that field after two records exchange their contents.
func (v valueView) swapper() func(int, int) {
	if v.kind() != reflect.Slice {
		panic("reflect.Swapper: expected slice")
	}
	if !v.usesSlots() {
		return reflect.Swapper(v.sequence().Interface())
	}
	a := v.sequenceSlots()
	return func(i, j int) {
		x, y := storage.Copy(a[i]), storage.Copy(a[j])
		storage.Store(&a[i], y)
		storage.Store(&a[j], x)
	}
}

// Named scalars and script interfaces share typed Go backing slices.
// Keep their declared types while writes still reach the original array.
type sequenceCell struct {
	a     reflect.Value
	index int
	seq   *SequenceOps
}

func (c sequenceCell) LoadSlot() Slot {
	value := c.a.Index(c.index)
	switch c.seq.Elem {
	case EmptyRecord:
		return Slot{X: Fields{}}
	case Callable:
		return Slot{X: value.Interface()}
	}
	return nativeSlot(value, c.seq.Elem)
}

func (c sequenceCell) StoreSlot(s Slot) { c.seq.assign(c.a.Interface(), c.index, s) }
func (c sequenceCell) Address() any     { return c.a.Index(c.index).Addr().Interface() }
