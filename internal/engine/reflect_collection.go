package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

func (q *querySet) bindCollections() {
	q.function("reflect.MakeMap", reflect.MakeMap, func(i *Instance, r []Slot) { r[0] = i.reflectMap(r[0].X.(Type), 0) })
	q.function("reflect.MakeMapWithSize", reflect.MakeMapWithSize, func(i *Instance, r []Slot) { r[0] = i.reflectMap(r[0].X.(Type), r[1].I) })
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
	q.function("reflect.DeepEqual", reflect.DeepEqual, func(i *Instance, r []Slot) {
		r[0] = Slot{B: make(visitedPairs).equal(i.valueOf(r[0].X), i.valueOf(r[1].X))}
	})
	q.method("Slice", reflect.Value.Slice, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).slice(r[1].I, r[2].I, nil).slot()
	})
	q.method("Slice3", reflect.Value.Slice3, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).slice(r[1].I, r[2].I, &r[3].I).slot()
	})
	q.method("Clear", reflect.Value.Clear, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if v.valid() && !v.canInterface() {
			panic("reflect: using value obtained using unexported field")
		}
		switch {
		case v.box == nil:
			v.native.Clear()
		case v.box.typ.Kind.IsMap():
			mapClear(v.data())
		case v.box.typ.Kind.RecordSequence() && v.box.typ.Kind.IsSlice():
			clearRecords(v.sequenceSlots(), v.box.typ.elementLayout().Zero)
		case v.box.typ.Kind.IsSlice():
			v.sequence().Clear()
		default:
			panic(&reflect.ValueError{Method: "reflect.Value.Clear", Kind: v.kind()})
		}
	})
	q.method("MapIndex", reflect.Value.MapIndex, func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).mapIndex(valueAt(r[1])).slot()
	})
	q.method("SetMapIndex", reflect.Value.SetMapIndex, func(_ *Instance, r []Slot) {
		exportedView(r[0]).setMapIndex(exportedView(r[1]), exportedView(r[2]))
	})
}

func exportedView(s Slot) valueView {
	v := valueAt(s)
	v.requireExportedMethod("collection operation")
	if v.access != reflectx.Public {
		panic("reflect: using value obtained using unexported field")
	}
	return v
}

func checkReflectedSize(t Type, n int) {
	if reflectx.Kind(t) != reflect.Slice {
		panic("reflect: expected a slice")
	}
	if n < 0 || n > SliceLimit(reflectx.Elem(t) == reflect.TypeFor[byte]()) {
		panic("slice length exceeds limit")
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

func (v valueView) usesSlots() bool {
	return v.box != nil && (v.box.typ.Kind.SlotArray() || v.box.typ.Kind.slotSlice())
}

func (v valueView) sequenceSlots() []Slot {
	if !v.usesSlots() {
		panic("reflect: expected script sequence")
	}
	return v.sequence().Interface().([]Slot)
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
	out := reflected(i, t, data)
	out.access = v.access.Inherited()
	return out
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
			return v.appendSlots(items.([]Slot))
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
		return v.appendSlots(storage.Snapshot(src.sequenceSlots()))
	}
	return v.withSlice(reflect.AppendSlice(dst, s))
}

func (v valueView) withSlice(s reflect.Value) valueView {
	if v.box == nil {
		return v.nativeChild(s)
	}
	return reflected(v.box.owner, v.box.typ, Slot{X: s.Interface()})
}

func (v valueView) appendSlots(raw []Slot) valueView {
	a := v.sequenceSlots()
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

func (i *Instance) reflectMap(t Type, size int) Slot {
	d := i.program.code.Reflected[t]
	if d == nil || !d.Kind.IsMap() {
		panic("reflect.MakeMap: expected a map type")
	}
	return reflected(i, d, makeMapStorage(d.Kind.MapStorage(), size)).slot()
}

// A script key must be boxed exactly as for m[k], including the original
// value retained by the map for iteration.
func (v valueView) mapOperand(key valueView) Slot {
	x := v.box
	t := x.typ.MapKey
	if t == nil {
		panic("reflect: expected a map")
	}
	// Reading a private key is permitted, but its result stays private.
	key.access = reflectx.Public
	raw := key.argument(x.owner, t)
	if t.Kind.BoxedKey() && !t.Kind.IsInterface() {
		return t.box(x.owner, raw)
	}
	return raw
}

func (v valueView) mapIndex(key valueView) valueView {
	var out valueView
	if v.box == nil {
		out = v.nativeChild(v.native.MapIndex(key.nativeArgument()))
	} else {
		k, m := v.mapOperand(key), v.data()
		raw, ok := mapLookup(m, k)
		if ok {
			out = reflected(v.box.owner, v.box.typ.Elem, raw)
		}
	}
	out.access = max(v.access, key.access).Inherited()
	return out
}

func (v valueView) setMapIndex(key, val valueView) {
	if v.box == nil {
		v.native.SetMapIndex(key.nativeArgument(), val.nativeArgument())
		return
	}
	k, m := v.mapOperand(key), v.data()
	if !val.valid() {
		mapDelete(m, k)
		return
	}
	mapPut(m, k, val.argument(v.box.owner, v.box.typ.Elem))
}

// Keep the same live cursor as a range loop. Re-reading a key from the
// map would lose NaN entries and would see changes after Next.
type reflectedIterator struct {
	owner  valueView
	cursor Slot
	pair   [3]Slot
}

func (v valueView) mapRange() *reflectedIterator {
	it := &reflectedIterator{owner: v}
	if v.box == nil {
		it.cursor.X = v.native.MapRange()
	} else {
		if !v.box.typ.Kind.IsMap() {
			panic("reflect: MapRange of non-map")
		}
		it.cursor = mapIterator(v.data())
	}
	return it
}

func (it *reflectedIterator) next() bool {
	if it.owner.box != nil {
		mapNext(it.cursor, it.pair[:])
		return it.pair[0].B
	}
	return it.cursor.X.(*reflect.MapIter).Next()
}

func (it *reflectedIterator) current(key bool) valueView {
	v := it.owner
	if x := v.box; x != nil {
		if !it.pair[0].B {
			panic("reflect: map iterator has no current entry")
		}
		t, raw := x.typ.Elem, it.pair[2]
		if key {
			t, raw = x.typ.MapKey, it.pair[1]
		}
		item := reflected(x.owner, t, raw)
		item.access = v.access.Inherited()
		return item
	}
	cur := it.cursor.X.(*reflect.MapIter)
	if key {
		return v.nativeChild(cur.Key())
	}
	return v.nativeChild(cur.Value())
}

func mapIterAt(s Slot) *reflectedIterator {
	cell := &resolvePointer(nil, s.X, s.I).X.(Fields)[0]
	if cell.X == nil {
		cell.X = &reflectedIterator{}
	}
	return cell.X.(*reflectedIterator)
}

func (q *querySet) bindMapIteration() {
	q.method("MapRange", reflect.Value.MapRange, func(_ *Instance, r []Slot) {
		it := valueAt(r[0]).mapRange()
		r[0] = Slot{X: &Slot{X: Fields{{X: it}}}}
	})
	q.method("MapKeys", reflect.Value.MapKeys, func(_ *Instance, r []Slot) {
		it := valueAt(r[0]).mapRange()
		keys := make([]Slot, 0)
		for it.next() {
			keys = append(keys, it.current(true).slot())
		}
		r[0] = Slot{X: keys}
	})
	q.method("SetIterKey", reflect.Value.SetIterKey, func(_ *Instance, r []Slot) {
		valueAt(r[0]).set(mapIterAt(r[1]).current(true))
	})
	q.method("SetIterValue", reflect.Value.SetIterValue, func(_ *Instance, r []Slot) {
		valueAt(r[0]).set(mapIterAt(r[1]).current(false))
	})
	q.method("Next", (*reflect.MapIter).Next, func(_ *Instance, r []Slot) { r[0] = Slot{B: mapIterAt(r[0]).next()} })
	q.method("Key", (*reflect.MapIter).Key, func(_ *Instance, r []Slot) { r[0] = mapIterAt(r[0]).current(true).slot() })
	q.method("Value", (*reflect.MapIter).Value, func(_ *Instance, r []Slot) { r[0] = mapIterAt(r[0]).current(false).slot() })
	q.method("Reset", (*reflect.MapIter).Reset, func(_ *Instance, r []Slot) {
		it := mapIterAt(r[0])
		v := valueAt(r[1])
		*it = reflectedIterator{}
		if v.valid() {
			*it = *v.mapRange()
		}
	})
}

const DynamicSelectMode Reg = 1

// Reflected channel calls prepare the same selection as a script select.
// A suspended call keeps its operands in the frame, never on a Go stack.
type dynamicSelect struct {
	Selection
	owner    *Instance
	operands []Slot
	recv     []*DynamicType
	mode     reflect.SelectDir
}

func selectState(in Instruction, r []Slot) (*Selection, []Slot) {
	if in.A == 0 {
		return r[in.D].X.(*Selection), r
	}
	s := r[0].X.(*dynamicSelect)
	return &s.Selection, s.operands
}

// Ordinary select arms carry a branch target. Dynamic arms carry the
// one-based case number, then return through the native query frame.
func selectTarget(in Instruction, r []Slot, chosen Reg, next int) int {
	if in.Op == OpSelect && in.A == DynamicSelectMode {
		r[0].X.(*dynamicSelect).finish(r, chosen)
		return next
	}
	return int(chosen)
}

func (q *querySet) bindChannels() {
	selectCases := nativeQueryFunc(func(i *Instance, r []Slot) {
		cases := sliceOf[Slot](r[0].X)
		s := newDynamicSelect(i, len(cases), 0)
		for j, c := range cases {
			fields := c.X.(Fields)
			s.add(j, reflect.SelectDir(fields[0].I), exportedView(fields[1]), exportedView(fields[2]))
		}
		r[0] = Slot{X: s}
	})
	q.add("reflect.Select", queryTarget{Run: NativeQuery{&selectCases}, Sig: reflect.TypeOf(reflect.Select), Selects: true})
	method := func(name string, expr any, dir reflect.SelectDir, try bool) {
		run := nativeQueryFunc(func(i *Instance, r []Slot) {
			var send valueView
			if dir == reflect.SelectSend {
				send = exportedView(r[1])
			}
			s := newDynamicSelect(i, 1, dir)
			s.add(0, dir, exportedView(r[0]), send)
			if try {
				s.Fallback = 2
			}
			r[0] = Slot{X: s}
		})
		q.add(name, queryTarget{Run: NativeQuery{&run}, Sig: reflect.TypeOf(expr), Form: MethodQuery, Selects: true})
	}
	method("Send", reflect.Value.Send, reflect.SelectSend, false)
	method("TrySend", reflect.Value.TrySend, reflect.SelectSend, true)
	method("Recv", reflect.Value.Recv, reflect.SelectRecv, false)
	method("TryRecv", reflect.Value.TryRecv, reflect.SelectRecv, true)
	q.method("Close", reflect.Value.Close, func(_ *Instance, r []Slot) {
		ch := exportedView(r[0])
		raw, _, _ := ch.channelOperand(reflect.SelectSend)
		reflect.ValueOf(raw.X).Close()
	})
	q.function("reflect.MakeChan", reflect.MakeChan, func(i *Instance, r []Slot) {
		t, n := r[0].X.(Type), r[1].I
		if n > MaxElements {
			panic("channel capacity exceeds limit")
		}
		if native, ok := t.(reflect.Type); ok {
			r[0] = valueView{native: reflect.MakeChan(native, n), owner: i}.slot()
			return
		}
		d := i.program.code.Reflected[t]
		if d == nil || !d.Kind.IsChannel() || d.Kind.channelDir() != reflect.BothDir {
			panic("reflect.MakeChan: expected bidirectional channel")
		}
		var values [2]Slot
		values[1].I = n
		channelStep(values[:], Instruction{Op: OpChanMake, A: 1, B: Reg(d.Kind.ChannelElem())})
		r[0] = reflected(i, d, values[0]).slot()
	})
}

func (v valueView) channelSize(op Opcode) int {
	pair := [2]Slot{{}, v.data()}
	channelStep(pair[:], Instruction{Op: op, A: 1, B: Reg(v.box.typ.Kind.ChannelElem())})
	return pair[0].I
}

func (v valueView) channelOperand(dir reflect.SelectDir) (Slot, *DynamicType, Kind) {
	if v.kind() != reflect.Chan {
		panic("reflect: expected channel")
	}
	checkDir := func(ch reflect.ChanDir) {
		if dir == reflect.SelectSend && ch == reflect.RecvDir || dir == reflect.SelectRecv && ch == reflect.SendDir {
			panic("reflect: invalid channel direction")
		}
	}
	if x := v.box; x != nil {
		k := x.typ.Kind
		checkDir(k.channelDir())
		return v.data(), x.typ.Elem, k.ChannelElem()
	}
	t := v.native.Type()
	checkDir(t.ChanDir())
	elem := v.owner.program.code.Reflected[t.Elem()]
	if elem == nil {
		// A host channel boxed as any may have no script declaration.
		for _, k := range channelElements {
			if k.NativeType() == t.Elem() {
				elem = &DynamicType{Kind: k, Native: true, ReflectInfo: &ReflectInfo{View: t.Elem()}}
				break
			}
		}
		if elem == nil {
			panic("reflect: unsupported channel element")
		}
	}
	return Slot{X: v.native.Interface()}, elem, elem.Kind
}

func newDynamicSelect(i *Instance, n int, mode reflect.SelectDir) *dynamicSelect {
	// Arm IDs are one-based and every operand is a 16-bit register.
	if n > 1<<16-1 {
		panic("reflect.Select: too many cases")
	}
	return &dynamicSelect{
		Selection: Selection{Arms: make([]SelectArm, 0, n)},
		owner:     i, mode: mode,
		operands: make([]Slot, 2, min(1<<16, 2+2*n)),
		recv:     make([]*DynamicType, n),
	}
}

func (s *dynamicSelect) add(j int, dir reflect.SelectDir, ch, send valueView) {
	id := Reg(j + 1)
	switch dir {
	case reflect.SelectDefault:
		if s.Fallback != 0 || ch.valid() || send.valid() {
			panic("reflect.Select: invalid default")
		}
		s.Fallback = id
		return
	case reflect.SelectRecv:
		if send.valid() {
			panic("reflect.Select: receive with send value")
		}
	case reflect.SelectSend:
	default:
		panic("reflect.Select: invalid direction")
	}
	if !ch.valid() && s.mode == 0 {
		return
	}
	if len(s.operands) >= 1<<16 || dir == reflect.SelectSend && len(s.operands) == 1<<16-1 {
		panic("reflect.Select: too many operands")
	}
	raw, elem, k := ch.channelOperand(dir)
	arm := SelectArm{Instruction: Instruction{Op: OpChanRecvOK, A: Reg(len(s.operands)), B: Reg(k)}, PC: id}
	s.operands = append(s.operands, raw)
	if dir == reflect.SelectSend {
		arm.Op, arm.D = OpChanSend, Reg(len(s.operands))
		s.operands = append(s.operands, send.argument(s.owner, elem))
	} else {
		s.recv[j] = elem
	}
	s.Arms = append(s.Arms, arm)
}

func (s *dynamicSelect) finish(r []Slot, chosen Reg) {
	if s.mode == reflect.SelectSend {
		r[0] = Slot{B: chosen == 1}
		return
	}
	j := int(chosen) - 1
	if s.mode == 0 {
		r[0] = Slot{I: j}
		r = r[1:]
	}
	r[0], r[1] = Slot{}, Slot{}
	if chosen == s.Fallback || s.recv[j] == nil {
		return
	}
	t := s.recv[j]
	raw, ok := s.operands[0], s.operands[1].B
	if !ok {
		raw = t.Kind.ZeroSlot(t.Shape)
	}
	r[0], r[1] = reflected(s.owner, t, raw).slot(), Slot{B: ok}
}
