package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
)

type borrowedType struct {
	owner   *Instance
	typ     *DynamicType
	storage int
}

func (b borrowedType) slot(src reflect.Value) Slot {
	return Slot{X: src.Interface(), I: b.storage}
}

func (t *DynamicType) checkHostCapacity(size int) {
	if size > MaxElements {
		panic("slice length exceeds limit")
	}
	if t.Kind.RecordSequence() {
		t.elementLayout().CheckCapacity(size)
	}
}

type slicePlan []hostabi.Window[borrowedType]

func (p *slicePlan) add(src reflect.Value, typ reflect.Type, meta borrowedType, target *reflect.Value) {
	*p = append(*p, hostabi.Window[borrowedType]{Source: src, Type: typ, Meta: meta, Target: target})
}

// Collect all argument windows before converting the first element. The
// reflected adapter may already have supplied some destination headers.
func (n *nativeValues) borrowWindows(args []reflect.Value, plan slicePlan) error {
	scan := sliceScan{slicePlan: plan}
	for _, arg := range args {
		if err := scan.collect(arg.Interface()); err != nil {
			return err
		}
	}
	n.Borrow(scan.slicePlan)
	return n.fillStores()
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

func scriptSliceBox(x any) *scriptBox {
	if b, ok := x.(*scriptBox); ok && b.initialized() && b.typ.Kind.IsSlice() {
		return b
	}
	return nil
}

func (p *sliceScan) interfaces(a []any) error {
	if cap(a) == 0 {
		return nil
	}
	var owner *Instance
	for _, x := range a[:cap(a)] {
		box, ok := x.(*scriptBox)
		if !ok || !box.initialized() {
			continue
		}
		if box.typ.Kind.IsSlice() && box.typ.Kind != AnySlice {
			if err := p.collect(box); err != nil {
				return err
			}
		} else if box.owner.boxBinding(box) == nil {
			continue
		}
		owner = box.owner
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
		if b := scriptSliceBox(raw.X); b != nil {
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

// Discover replacements before write-back so all new views of the same
// allocation return to the script with a shared backing store.
func (n *nativeValues) returnWindows() {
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
}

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

// Prepare the same storage on the initial call and on callback reentry.
func (n *nativeValues) fillStores() error {
	for _, c := range n.Stores {
		if c.Meta.typ != nil {
			d := n.view(c.Meta.owner)
			if err := d.fill(c.Meta.typ, c.Meta.slot(c.Source), c.Native); err != nil {
				return err
			}
			continue
		}
		dst := c.Native.Interface().([]any)
		for j, item := range c.Source.Interface().([]any) {
			x := hostAny(&Slot{X: item})
			if b := scriptSliceBox(x); b != nil {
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
	t := c.Meta.typ
	switch {
	case t == nil:
		src := c.Source.Interface().([]any)
		for j, v := range c.Native.Interface().([]any) {
			src[j] = c.Meta.owner.boxNative(n.restore(v))
		}
	case t.Kind.slotSlice():
		// Decode every element before writing through live script cells.
		raw := n.decode(t, c.Native)
		storage.Assign(c.Source.Interface().([]Slot), raw.X.([]Slot))
	case t.Kind.IsSlice():
		hostabi.CopyElements(c.Source, c.Native)
	default:
		raw := n.decode(t, c.Native)
		c.Source.Clear()
		it := reflect.ValueOf(raw.X).MapRange()
		for it.Next() {
			c.Source.SetMapIndex(it.Key(), it.Value())
		}
	}
}
