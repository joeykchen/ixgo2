package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func (q *querySet) bindCollections() {
	q.function("reflect.MakeMap", reflect.TypeOf(reflect.MakeMap), func(i *Instance, r []Slot) { r[0] = i.reflectMap(r[0].X.(Type), 0) })
	q.function("reflect.MakeMapWithSize", reflect.TypeOf(reflect.MakeMapWithSize), func(i *Instance, r []Slot) { r[0] = i.reflectMap(r[0].X.(Type), r[1].I) })
	q.bindSequences()
	q.readValue("Len", reflect.TypeOf(reflect.Value.Len), func(v valueView) Slot { return Slot{I: v.length()} })
	q.readValue("Cap", reflect.TypeOf(reflect.Value.Cap), func(v valueView) Slot {
		if v.box != nil && v.box.typ.Kind.IsChannel() {
			return Slot{I: channelSize(v.data().X, OpChanCap)}
		}
		return Slot{I: v.sequence().Cap()}
	})
	q.function("reflect.DeepEqual", reflect.TypeOf(reflect.DeepEqual), func(i *Instance, r []Slot) {
		r[0] = vm.Boolean(make(visitedPairs).equal(i.valueOf(r[0].X), i.valueOf(r[1].X)))
	})
	q.method("Clear", reflect.TypeOf(reflect.Value.Clear), func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if v.valid() && !v.canInterface() {
			panic("reflect: using value obtained using unexported field")
		}
		switch {
		case v.box == nil:
			v.native.Clear()
		case v.box.typ.Kind.IsMap():
			mapClear(v.data())
		case v.box.typ.Kind.RecordSequence():
			v.box.typ.elementLayout().Clear(v.sequenceSlots())
		case v.box.typ.Kind.IsSlice():
			v.sequence().Clear()
		default:
			panic(&reflect.ValueError{Method: "reflect.Value.Clear", Kind: v.kind()})
		}
	})
	q.method("MapIndex", reflect.TypeOf(reflect.Value.MapIndex), func(_ *Instance, r []Slot) {
		r[0] = valueAt(r[0]).mapIndex(valueAt(r[1])).slot()
	})
	q.method("SetMapIndex", reflect.TypeOf(reflect.Value.SetMapIndex), func(_ *Instance, r []Slot) {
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
			return channelSize(v.data().X, OpChanLen)
		}
	}
	return v.read().Len()
}

func nativeMapLimit(t reflect.Type) int {
	size := t.Key().Size() + t.Elem().Size()
	return min(MaxElements, maxByteLength/int(max(1, size)))
}

func (i *Instance) reflectMap(t Type, size int) Slot {
	if d := i.program.code.Reflected[t]; d != nil && d.Kind.IsMap() {
		return reflected(i, d, makeMapStorage(d.Kind.MapStorage(), size)).slot()
	}
	n, ok := t.(reflect.Type)
	if !ok || n.Kind() != reflect.Map {
		panic("reflect.MakeMap: expected a map type")
	}
	if size > nativeMapLimit(n) {
		panic("map capacity exceeds limit")
	}
	return valueView{owner: i, native: reflect.MakeMapWithSize(n, size)}.slot()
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

// A native map must compare boxed script values by their Go keys, even
// inside an array or struct. Normalize a copy, leaving the caller's key intact.
func (i *Instance) nativeMapKey(k reflect.Value) reflect.Value {
	if !k.CanInterface() {
		return k
	}
	if k.Type() == reflect.TypeFor[*scriptBox]() {
		return i.internMapKey(i.checkedBox(k.Interface()))
	}
	if !containsInterface(k.Type()) {
		return k
	}
	out := reflect.New(k.Type()).Elem()
	out.Set(k)
	switch k.Kind() {
	case reflect.Interface:
		if !k.IsNil() {
			out.Set(i.nativeMapKey(k.Elem()))
		}
	case reflect.Array:
		for j := range k.Len() {
			out.Index(j).Set(i.nativeMapKey(k.Index(j)))
		}
	case reflect.Struct:
		for j := range k.NumField() {
			if out.Field(j).CanSet() {
				out.Field(j).Set(i.nativeMapKey(k.Field(j)))
			}
		}
	}
	return out
}

// Weak interning allows deleted keys to be collected. Non-reflexive
// values need a fresh identity on each insertion, even for the same box.
func (i *Instance) internMapKey(box *scriptBox) reflect.Value {
	id := hashKey(Slot{X: box})
	if _, script := id.(scriptKey); !script {
		return reflect.ValueOf(id)
	}
	if i.mapKeys == nil {
		i.mapKeys = storage.NewInternPool(hashKey, storage.Weaken[scriptBox])
	}
	key := i.mapKeys.Intern(box.typ.ID, id, func() Slot {
		clone := *box
		return Slot{X: &clone}
	})
	return reflect.ValueOf(key.X)
}

func (v valueView) mapIndex(key valueView) valueView {
	var out valueView
	if v.box == nil {
		k := v.owner.nativeMapKey(key.nativeArgument())
		out = v.nativeChild(v.native.MapIndex(k))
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
		k := v.owner.nativeMapKey(key.nativeArgument())
		if val.valid() && v.native.Len() >= nativeMapLimit(v.native.Type()) && !v.native.MapIndex(k).IsValid() {
			panic("map capacity exceeds limit")
		}
		v.native.SetMapIndex(k, val.nativeArgument())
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
		return it.pair[0].Bool()
	}
	return it.cursor.X.(*reflect.MapIter).Next()
}

func (it *reflectedIterator) current(key bool) valueView {
	v := it.owner
	if x := v.box; x != nil {
		if !it.pair[0].Bool() {
			panic("reflect: map iterator has no current entry")
		}
		t, raw := x.typ.Elem, it.pair[2]
		if key {
			t, raw = x.typ.MapKey, it.pair[1]
		}
		return v.inheritAccess(reflected(x.owner, t, raw))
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
	q.readValue("MapRange", reflect.TypeOf(reflect.Value.MapRange), func(v valueView) Slot {
		return Slot{X: &Slot{X: Fields{{X: v.mapRange()}}}}
	})
	q.readValue("MapKeys", reflect.TypeOf(reflect.Value.MapKeys), func(v valueView) Slot {
		it := v.mapRange()
		keys := make([]Slot, 0)
		for it.next() {
			keys = append(keys, it.current(true).slot())
		}
		return Slot{X: keys}
	})
	q.method("SetIterKey", reflect.TypeOf(reflect.Value.SetIterKey), func(_ *Instance, r []Slot) {
		valueAt(r[0]).set(mapIterAt(r[1]).current(true))
	})
	q.method("SetIterValue", reflect.TypeOf(reflect.Value.SetIterValue), func(_ *Instance, r []Slot) {
		valueAt(r[0]).set(mapIterAt(r[1]).current(false))
	})
	q.method("Next", reflect.TypeOf((*reflect.MapIter).Next), func(_ *Instance, r []Slot) { r[0] = vm.Boolean(mapIterAt(r[0]).next()) })
	q.method("Key", reflect.TypeOf((*reflect.MapIter).Key), func(_ *Instance, r []Slot) { r[0] = mapIterAt(r[0]).current(true).slot() })
	q.method("Value", reflect.TypeOf((*reflect.MapIter).Value), func(_ *Instance, r []Slot) { r[0] = mapIterAt(r[0]).current(false).slot() })
	q.method("Reset", reflect.TypeOf((*reflect.MapIter).Reset), func(_ *Instance, r []Slot) {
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
	q.method("Close", reflect.TypeOf(reflect.Value.Close), func(_ *Instance, r []Slot) {
		ch := exportedView(r[0])
		raw, _, _ := ch.channelOperand(reflect.SelectSend)
		reflect.ValueOf(raw.X).Close()
	})
	q.function("reflect.MakeChan", reflect.TypeOf(reflect.MakeChan), func(i *Instance, r []Slot) {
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
	elemType := t.Elem()
	elem := v.owner.program.code.Reflected[elemType]
	if elem == nil {
		// A host channel boxed as any may have no script declaration.
		for _, k := range channelElements {
			if k.NativeType() == elemType {
				elem = &DynamicType{Kind: k, Native: true, ReflectInfo: &ReflectInfo{View: elemType}}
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
		r[0] = vm.Boolean(chosen == 1)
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
	raw, ok := s.operands[0], s.operands[1].Bool()
	if !ok {
		raw = t.Kind.ZeroSlot(t.Shape)
	}
	r[0], r[1] = reflected(s.owner, t, raw).slot(), vm.Boolean(ok)
}
