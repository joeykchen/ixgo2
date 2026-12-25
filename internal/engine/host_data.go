package engine

import (
	"fmt"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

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

func needsBorrow(x any) bool {
	switch x.(type) {
	case *scriptBox, []any:
		return true
	}
	return false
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

func (n *nativeValues) mustPrepare(args []reflect.Value, plan slicePlan) {
	if err := n.prepare(args, plan); err != nil {
		panic(err)
	}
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
		t.checkHostCapacity(v.Len())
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
			mapPut(out, key, val)
		}
		return out
	case (k.IsSlice() || k.IsArray()) && v.Type() != k.NativeType():
		data := reflect.MakeSlice(reflect.TypeOf(k.Sequence().zero), v.Len(), v.Len())
		hostabi.CopyElements(data, v)
		return Slot{X: data.Interface()}
	}
	return nativeSlot(v, k)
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
