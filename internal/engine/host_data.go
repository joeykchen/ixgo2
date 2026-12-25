package engine

import (
	"fmt"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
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

func (n *nativeValues) arguments(args []any) ([]any, error) {
	if args == nil {
		return nil, nil
	}
	values := make([]reflect.Value, len(args))
	for j, x := range args {
		values[j] = reflectAny(hostAny(&Slot{X: x}))
	}
	if err := n.prepare(values, nil); err != nil {
		return nil, err
	}
	out := make([]any, len(values))
	for j, v := range values {
		out[j] = v.Interface()
	}
	return out, nil
}

// Keep aliases in a single call attached to the same temporary. The ordinary
// scalar, slice and native object cases need no temporary storage.
type nativeValues struct {
	// Keep the first borrowed address inline. Most host calls borrow one
	// pointer, so the common path avoids allocating a reference container.
	first    nativeRef
	hasFirst bool
	rest     map[*Slot]*nativeRef
	hostabi.Aliases[borrowedType]
}

type borrowedType struct {
	owner   *Instance
	typ     *DynamicType
	storage int
}

func (b borrowedType) slot(src reflect.Value) Slot {
	return Slot{X: src.Interface(), I: b.storage}
}

type nativeRef struct {
	cell   *Slot
	owner  *Instance
	source Slot
	typ    *DynamicType
	ptr    reflect.Value
}

// Keep a single borrowed cell inline. Only additional addresses need an
// index. Each record stays stable across reentry.
func (n *nativeValues) get(cell *Slot) *nativeRef {
	if !n.hasFirst {
		return nil
	}
	if n.first.cell == cell {
		return &n.first
	}
	return n.rest[cell]
}

func (n *nativeValues) all(yield func(*nativeRef) bool) {
	if !n.hasFirst || !yield(&n.first) {
		return
	}
	for _, ref := range n.rest {
		if !yield(ref) {
			return
		}
	}
}

func (t *DynamicType) checkHostCapacity(size int) {
	if size > MaxElements {
		panic("slice length exceeds limit")
	}
	if t.Kind.RecordSequence() {
		t.elementLayout().CheckCapacity(size)
	}
}

func (n *nativeValues) commit() {
	var out slicePlan
	for ref := range n.all {
		if ref.typ != nil {
			out.returned(n, ref.owner, ref.typ, ref.ptr.Elem())
		}
	}
	// A host can replace elements of a borrowed container without
	// replacing the top-level header.
	for _, c := range n.Stores {
		t := c.Meta.typ
		if !t.hasView() {
			continue
		}
		switch {
		case t.Kind.IsMap():
			out.returned(n, c.Meta.owner, t, c.Native)
		case t.Kind.slotSlice() && !t.Elem.Kind.IsScalar():
			for j := range c.Native.Len() {
				out.returned(n, c.Meta.owner, t.Elem, c.Native.Index(j))
			}
		}
	}
	n.Return(out, func(meta borrowedType, size int) {
		meta.typ.checkHostCapacity(size)
	})
	for _, c := range n.Stores {
		n.writeBack(c)
	}
	for ref := range n.all {
		if ref.typ != nil {
			storage.Store(ref.cell, n.fromNative(ref.typ, ref.ptr.Elem()))
		}
	}
}

func (n *nativeValues) refresh() {
	if err := n.fillStores(); err != nil {
		panic(err)
	}
	for ref := range n.all {
		if ref.typ == nil {
			continue
		}
		d := DataView{owner: ref.owner, borrow: n}
		v, err := d.value(ref.typ, storage.Read(*ref.cell), ref.ptr.Type().Elem())
		if err != nil {
			panic(err)
		}
		ref.ptr.Elem().Set(v)
	}
}

func needsBorrow(x any) bool {
	switch x.(type) {
	case *scriptBox, []any:
		return true
	}
	return false
}

func (n *nativeValues) argument(v any) (any, error) {
	if a, ok := v.([]any); ok {
		if prior, ok := n.Lookup(reflect.ValueOf(a), reflect.TypeOf(a)); ok {
			return prior.Interface(), nil
		}
	}
	b, ok := v.(*scriptBox)
	if !ok {
		return v, nil
	}
	if !b.initialized() {
		return nil, fmt.Errorf("ixgo2: invalid script value")
	}
	t := b.typ
	if t.Kind != PointerKind {
		return (&DataView{owner: b.owner, borrow: n}).read(t, b.value)
	}
	if !t.hasView() || t.Elem == nil || b.value.I < 0 {
		return nil, unsupportedData(t)
	}
	cell := stableCell(b.value)
	if cell == nil {
		if p := n.Element(reflect.ValueOf(b.value.X)); p.IsValid() {
			return p.Interface(), nil
		}
		if b.value.I == 0 && t.NilPointer != nil && reflect.TypeOf(b.value.X) == reflect.TypeOf(t.NilPointer) {
			return b.value.X, nil
		}
		return nil, unsupportedData(t)
	}
	ptr, err := n.pointerWith(cell, nativeRef{typ: t.Elem, owner: b.owner, source: b.value}, nil)
	if err != nil {
		return nil, err
	}
	return ptr.Interface(), nil
}

func (n *nativeValues) pointerWith(cell *Slot, ref nativeRef, typ reflect.Type) (reflect.Value, error) {
	// Host-owned storage is already live across callbacks.
	if r, ok := ref.source.X.(*nativeRecord); ok && (typ == nil || r.ptr.Type().Elem() == typ) {
		return r.ptr, nil
	}
	if prior := n.get(cell); prior != nil {
		return prior.ptr, nil
	}
	d := DataView{owner: ref.owner, borrow: n}
	if typ == nil {
		var err error
		typ, err = d.Layout(ref.typ)
		if err != nil {
			return reflect.Value{}, err
		}
	}
	data, err := d.value(ref.typ, storage.Read(*cell), typ)
	if err != nil {
		return reflect.Value{}, err
	}
	ref.ptr = reflect.New(typ)
	ref.ptr.Elem().Set(data)
	ref.cell = cell
	if !n.hasFirst {
		n.first = ref
		n.hasFirst = true
	} else {
		if n.rest == nil {
			n.rest = make(map[*Slot]*nativeRef)
		}
		other := ref
		n.rest[cell] = &other
	}
	return ref.ptr, nil
}

func unsupportedData(t *DynamicType) error {
	return fmt.Errorf("ixgo2: cannot represent %s as native data", t.Name)
}

func (n *nativeValues) prepare(args []reflect.Value, plan slicePlan) error {
	scan := sliceScan{slicePlan: plan}
	for _, arg := range args {
		if err := scan.collect(arg.Interface()); err != nil {
			return err
		}
	}
	n.Borrow(scan.slicePlan)
	if err := n.fillStores(); err != nil {
		return err
	}
	for j, arg := range args {
		if x := arg.Interface(); needsBorrow(x) {
			v, err := n.argument(x)
			if err != nil {
				return err
			}
			args[j] = reflectAny(v)
		}
	}

	if !n.hasFirst {
		return nil
	}
	if n.rest != nil {
		for ref := range n.all {
			if ref.typ != nil && ref.typ.Kind == Structure {
				n.linkFields(args, ref.cell, ref.ptr.Elem())
			}
		}
	}
	for _, c := range n.Stores {
		if rows, ok := c.Source.Interface().([]Slot); ok {
			for j := range rows {
				n.linkCell(args, &rows[j], c.Native.Index(j))
			}
		}
	}
	return nil
}

// Rebase each borrowed address on its enclosing record or slice. Only the
// outer storage writes back, regardless of argument or map iteration order.
func (n *nativeValues) linkCell(args []reflect.Value, cell *Slot, dst reflect.Value) {
	if ref := n.get(cell); ref != nil {
		ptr := dst.Addr()
		for j, arg := range args {
			if arg.Kind() == reflect.Pointer && arg.Interface() == ref.ptr.Interface() {
				args[j] = ptr
			}
		}
		ref.ptr, ref.typ, ref.owner = ptr, nil, nil
	}
	n.linkFields(args, cell, dst)
}

func (n *nativeValues) linkFields(args []reflect.Value, cell *Slot, dst reflect.Value) {
	if fields, ok := cell.X.(Fields); ok {
		for j := range fields {
			n.linkCell(args, &fields[j], dst.Field(j))
		}
	}
}

func (n *nativeValues) mustPrepare(args []reflect.Value, plan slicePlan) {
	if err := n.prepare(args, plan); err != nil {
		panic(err)
	}
}

type slicePlan []hostabi.Window[borrowedType]

func (p *slicePlan) add(src reflect.Value, typ reflect.Type, meta borrowedType, target *reflect.Value) {
	*p = append(*p, hostabi.Window[borrowedType]{Source: src, Type: typ, Meta: meta, Target: target})
}

type sliceScan struct {
	slicePlan
	seen map[*scriptBox]bool
}

func (p *sliceScan) collect(x any) error {
	switch b := x.(type) {
	case []any:
		return p.interfaces(b)
	case *scriptBox:
		if !b.initialized() || p.seen[b] {
			return nil
		}
		t, raw := b.typ, b.value
		if t.Kind == PointerKind && t.hasView() {
			cell := stableCell(raw)
			if cell == nil {
				return nil
			}
			t, raw = t.Elem, storage.Read(*cell)
		}
		if !t.hasView() || t.Kind.IsScalar() || raw.X == nil {
			return nil
		}
		typ, err := (&DataView{owner: b.owner}).Layout(t)
		if err != nil {
			return err
		}
		// Interface elements can lead back to an enclosing script slice.
		if t.Kind.slotSlice() || t.Kind == Structure || t.Kind.IsMap() {
			if p.seen == nil {
				p.seen = make(map[*scriptBox]bool)
			}
			p.seen[b] = true
		}
		return p.walk(b.owner, t, raw, typ)
	}
	return nil
}

func (p *sliceScan) interfaces(a []any) error {
	if cap(a) == 0 {
		return nil
	}
	var owner *Instance
	for _, x := range a[:cap(a)] {
		if box, ok := x.(*scriptBox); ok && box.initialized() {
			if box.typ.Kind.IsSlice() && box.typ.Kind != AnySlice {
				if err := p.collect(box); err != nil {
					return err
				}
				owner = box.owner
			} else if box.owner.boxBinding(box) != nil {
				owner = box.owner
			}
		}
	}
	p.add(reflect.ValueOf(a), reflect.TypeOf(a), borrowedType{owner: owner}, nil)
	return nil
}

// Collect before materializing records and maps. Their fields can hold
// overlapping views just like separate top-level arguments.
func (p *sliceScan) walk(owner *Instance, t *DynamicType, raw Slot, typ reflect.Type) error {
	if t == nil || raw.X == nil {
		return nil
	}
	k := t.Kind
	if k == AnyKind {
		if b, ok := raw.X.(*scriptBox); ok && b.initialized() && b.typ.Kind.IsSlice() {
			return p.collect(b)
		}
		return nil
	}
	if k == AnySlice {
		return p.interfaces(raw.X.([]any))
	}
	if !t.hasView() {
		return nil
	}
	switch {
	case k == Structure:
		for j, x := range raw.X.(Fields) {
			if err := p.walk(owner, t.Fields[j], storage.Read(x), typ.Field(j).Type); err != nil {
				return err
			}
		}
	case k.IsSlice() || k.SlotArray():
		v := reflect.ValueOf(raw.X)
		if k.IsSlice() && v.Cap() > 0 && typ != v.Type() {
			p.add(v, typ, borrowedType{owner: owner, typ: t}, nil)
		}
		if k.slotSlice() || k.SlotArray() {
			items := raw.X.([]Slot)
			if k.IsSlice() {
				items = items[:cap(items)]
			}
			for _, x := range items {
				if err := p.walk(owner, t.Elem, storage.Read(x), typ.Elem()); err != nil {
					return err
				}
			}
		}
	case k.IsMap() && t.Elem != nil && !t.Elem.Kind.IsScalar():
		it := mapIterator(raw)
		var row [3]Slot
		for mapNext(it, row[:]); row[0].B; mapNext(it, row[:]) {
			if err := p.walk(owner, t.Elem, row[2], typ.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}

// Hosts can replace several fields with views of the same new allocation.
// Use the input plan in reverse before publishing any of their headers.
func (p *slicePlan) returned(n *nativeValues, owner *Instance, t *DynamicType, v reflect.Value) {
	if !t.hasView() {
		return
	}
	k := t.Kind
	switch {
	case k == Structure:
		for j, child := range t.Fields {
			p.returned(n, owner, child, v.Field(j))
		}
	case k.IsSlice() || k.SlotArray():
		if k.IsSlice() {
			if v.Cap() == 0 || v.Type() == k.NativeType() {
				return
			}
			if _, ok := n.Original(v); ok {
				return
			}
			if v.Cap() > MaxElements {
				panic("slice length exceeds limit")
			}
			v = reflect.ValueOf(v.Interface())
			p.add(v, reflect.TypeOf(k.Sequence().zero), borrowedType{owner: owner, typ: t}, nil)
			v = v.Slice(0, v.Cap())
		}
		if k.slotSlice() || k.SlotArray() {
			for j := range v.Len() {
				p.returned(n, owner, t.Elem, v.Index(j))
			}
		}
	case k.IsMap() && t.Elem != nil && !t.Elem.Kind.IsScalar():
		it := v.MapRange()
		for it.Next() {
			p.returned(n, owner, t.Elem, it.Value())
		}
	}
}
