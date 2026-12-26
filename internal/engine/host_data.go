package engine

import (
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

// Keep aliases in a single call attached to the same temporary. The ordinary
// scalar, slice and native object cases need no temporary storage.
type nativeValues struct {
	// Keep the first borrowed address inline. Most host calls borrow one
	// pointer, so the common path avoids allocating a reference container.
	first nativeRef
	rest  map[*Slot]*nativeRef
	hostabi.Aliases[borrowedType]
}

type nativeRef struct {
	cell   *Slot
	owner  *Instance
	source Slot
	typ    *DynamicType
	ptr    reflect.Value
}

// Every projection in this call shares one alias index. Recursion guards
// belong to the projection, so a later callback starts a fresh traversal.
func (n *nativeValues) view(owner *Instance) *DataView {
	return &DataView{owner: owner, borrow: n}
}

func (n *nativeValues) get(cell *Slot) *nativeRef {
	if cell != nil && n.first.cell == cell {
		return &n.first
	}
	return n.rest[cell]
}

func (n *nativeValues) all(yield func(*nativeRef) bool) {
	if n.first.cell == nil || !yield(&n.first) {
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

// Keep short calls on the stack without reserving extra slots on large
// calls. A parked callback retains this buffer until it returns.
func reflectArgs(n int) []reflect.Value {
	var pair [2]reflect.Value
	if n <= len(pair) {
		return pair[:n]
	}
	return make([]reflect.Value, n)
}

// The argument list is private to this call. Prepare all borrowed values
// together so pointers, fields and overlapping slices keep their aliases.
func withNative(args []any, use func() error) error {
	if !slices.ContainsFunc(args, needsBorrow) {
		return use()
	}
	values := reflectArgs(len(args))
	for j, x := range args {
		values[j] = reflectAny(x)
	}
	var n nativeValues
	if err := n.prepare(values, nil); err != nil {
		return err
	}
	defer n.commit()
	for j, v := range values {
		args[j] = v.Interface()
	}
	return use()
}

func (n *nativeValues) prepare(args []reflect.Value, plan slicePlan) error {
	if err := n.borrowWindows(args, plan); err != nil {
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

	if n.first.cell == nil {
		return nil
	}
	if n.rest != nil {
		for ref := range n.all {
			if ref.typ != nil && ref.typ.Kind == Structure {
				n.linkFields(args, ref.cell, ref.ptr.Elem())
			}
		}
	}
	for c := range n.Stores {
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
		return nil, errInvalidScriptValue
	}
	t := b.typ
	if t.Kind != PointerKind {
		return n.view(b.owner).read(t, b.value)
	}
	if !t.hasView() || t.Elem == nil || b.value.I < 0 {
		return nil, unsupportedData(t)
	}
	cell := stableCell(b.value)
	if cell == nil {
		raw := elementPointer(b.value.X)
		if p := n.Element(reflect.ValueOf(raw)); p.IsValid() {
			return p.Interface(), nil
		}
		if b.value.I == 0 && t.NilPointer != nil && reflect.TypeOf(raw) == reflect.TypeOf(t.NilPointer) {
			return raw, nil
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
	d := n.view(ref.owner)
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
	if n.first.cell == nil {
		n.first = ref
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

// Rebased fields have a nil type. Only their enclosing storage owns
// write-back and refresh, even when the host passed both addresses.
func (n *nativeValues) commit() {
	n.returnWindows()
	for c := range n.Stores {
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
		v, err := n.view(ref.owner).value(ref.typ, storage.Read(*ref.cell), ref.ptr.Type().Elem())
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
