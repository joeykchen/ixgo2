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

// WithNative lends a Go representation of an any argument to a synchronous
// codec. Pointers are written back when the call ends. For opaque handles,
// retained identities and script callbacks use Any instead.
func (f CallFrame) WithNative(i int, use func(any) error) error {
	var call nativeValues
	args := [...]reflect.Value{reflectAny(f.Any(i))}
	if err := call.prepare(args[:], nil); err != nil {
		return err
	}
	defer call.commit()
	return use(args[0].Interface())
}

// WithNativeArgs lends a []any or variadic tail as one argument list.
// Repeated pointers and record fields share their temporary storage.
func (f CallFrame) WithNativeArgs(i int, use func([]any) error) error {
	var n nativeValues
	args, err := n.arguments(HostSlice[any](f, i))
	if err != nil {
		return err
	}
	defer n.commit()
	return use(args)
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
	refs *nativeRefs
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

// Keep a single borrowed cell in the first allocation. Only additional
// addresses need an index. Each record stays stable across reentry.
type nativeRefs struct {
	first nativeRef
	rest  map[*Slot]*nativeRef
}

func (r *nativeRefs) get(cell *Slot) *nativeRef {
	if r == nil {
		return nil
	}
	if r.first.cell == cell {
		return &r.first
	}
	return r.rest[cell]
}

func (r *nativeRefs) all(yield func(*nativeRef) bool) {
	if r == nil || !yield(&r.first) {
		return
	}
	for _, ref := range r.rest {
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
	for ref := range n.refs.all {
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
	for ref := range n.refs.all {
		if ref.typ != nil {
			storage.Store(ref.cell, n.fromNative(ref.typ, ref.ptr.Elem()))
		}
	}
}

func (n *nativeValues) refresh() {
	if err := n.fillStores(); err != nil {
		panic(err)
	}
	for ref := range n.refs.all {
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
	if prior := n.refs.get(cell); prior != nil {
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
	ref.ptr = nativeRecordPointer(cell, typ)
	if !ref.ptr.IsValid() {
		data, err := d.value(ref.typ, storage.Read(*cell), typ)
		if err != nil {
			return reflect.Value{}, err
		}
		ref.ptr = reflect.New(typ)
		ref.ptr.Elem().Set(data)
	}
	ref.cell = cell
	if n.refs == nil {
		n.refs = &nativeRefs{first: ref}
	} else {
		if n.refs.rest == nil {
			n.refs.rest = make(map[*Slot]*nativeRef)
		}
		other := ref
		n.refs.rest[cell] = &other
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

	if n.refs == nil {
		return nil
	}
	if n.refs.rest != nil {
		for ref := range n.refs.all {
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
	if ref := n.refs.get(cell); ref != nil {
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

// ScalarPointer returns the live address passed to an any parameter, or nil
// if the pointer has no directly shared Go representation. Only *int, *bool,
// *string, *float64 and *any are supported. A host may keep the address
// after this invocation, but must serialize access with the instance.
func (f CallFrame) ScalarPointer(i int) any {
	v := f.Any(i)
	p, ok := v.(*scriptBox)
	if !ok {
		return sharedScalar(v)
	}
	if !p.initialized() || p.typ.NilPointer == nil || p.value.I < 0 {
		return nil
	}
	cell := stableCell(p.value)
	if cell == nil {
		if p.value.I == 0 {
			return sharedScalar(p.value.X)
		}
		return nil
	}
	if _, ok := p.typ.NilPointer.(*any); ok && p.value.I > 0 {
		if a := shareAnyField(cell, nil); a != nil && a.observer == nil {
			return &a.value.X
		}
		return nil
	}
	if cell.Kind == storage.ViewKind {
		return nil
	}
	switch p.typ.NilPointer.(type) {
	case *int:
		return &cell.I
	case *string:
		return &cell.Text
	case *float64:
		return &cell.F
	case *bool:
		return &cell.B
	case *any:
		return &cell.X
	}
	return nil
}

func sharedScalar(v any) any {
	switch v.(type) {
	case *int, *bool, *string, *float64, *any:
		if !nilHostPointer(v) {
			return v
		}
	}
	return nil
}

// AnyObserver receives the current value of a watched field and later
// assignments. Store runs synchronously and must not reenter the instance.
type AnyObserver interface {
	Store(any)
}

// WatchAny attaches observer to a script struct field passed as *any.
// The first registration publishes the current value. Repeated calls return
// the original observer. Copies of the struct do not inherit its observer.
// A field already exposed by ScalarPointer cannot be watched, and vice versa.
// Unsupported arguments return nil.
func (f CallFrame) WatchAny(i int, observer AnyObserver) AnyObserver {
	if observer == nil {
		return nil
	}
	field := shareAnyField(f.watchCell(i), observer)
	if field == nil {
		return nil
	}
	return field.observer
}

func (f CallFrame) watchCell(i int) *Slot {
	p, ok := f.Any(i).(*scriptBox)
	if !ok || !p.initialized() || p.value.I <= 0 {
		return nil
	}
	if _, ok := p.typ.NilPointer.(*any); !ok {
		return nil
	}
	return stableCell(p.value)
}

func WatchValue[T any](f CallFrame, i int) *T {
	cell := f.watchCell(i)
	if cell == nil {
		return nil
	}
	if cell.Kind != storage.ViewKind {
		shareAnyField(cell, new(valueCell[T]))
	}
	if c := typedField[T](cell); c != nil {
		return &c.value
	}
	return nil
}

func ValuePointer[T any](f CallFrame, i int, unpack func(any) T, pack func(T) any) *T {
	cell := f.watchCell(i)
	if cell == nil {
		if v := f.Any(i); v == nil || v == (*any)(nil) {
			return nil
		}
		panic("ixgo2: expected an addressable any field")
	}
	var c *valueCell[T]
	if cell.Kind == storage.ViewKind {
		c = typedField[T](cell)
		if c == nil {
			panic("ixgo2: incompatible shared field")
		}
		if c.unpack != nil {
			return &c.value
		}
	} else {
		c = new(valueCell[T])
	}
	c.value = unpack(storage.Read(*cell).X)
	c.unpack, c.pack = unpack, pack
	*cell = storage.View(c)
	return &c.value
}

// A read-only observer can become the backing storage without moving the
// address already published to its host.
type valueCell[T any] struct {
	value  T
	unpack func(any) T
	pack   func(T) any
}

func typedField[T any](cell *Slot) *valueCell[T] {
	v := cell.X
	if a, ok := v.(*anyField); ok {
		v = a.observer
	}
	c, _ := v.(*valueCell[T])
	return c
}

func (c *valueCell[T]) Store(v any)      { c.value, _ = v.(T) }
func (c *valueCell[T]) StoreSlot(v Slot) { c.value = c.unpack(v.X) }
func (c *valueCell[T]) LoadSlot() Slot {
	if c.pack != nil {
		return Slot{X: c.pack(c.value)}
	}
	return Slot{X: c.value}
}

// A raw *any must remain valid for the life of the field. Keep it and the
// watched representation mutually exclusive, including across record writes.
type anyField struct {
	value    Slot
	observer AnyObserver
}

func (a *anyField) LoadSlot() Slot { return a.value }
func (a *anyField) StoreSlot(v Slot) {
	a.value.X = v.X
	if a.observer != nil {
		a.observer.Store(Value{v, AnyKind}.Interface())
	}
}

// Register-relative addresses and native pointers have no stable VM cell.
func stableCell(addr Slot) *Slot {
	switch pointerOwner(addr.X).(type) {
	case *Slot, *heapObject, *nativeRecord:
		return resolvePointer(nil, addr.X, addr.I)
	}
	return nil
}

func shareAnyField(cell *Slot, observer AnyObserver) *anyField {
	if cell == nil {
		return nil
	}
	if cell.Kind == storage.ViewKind {
		a, _ := cell.X.(*anyField)
		return a
	}
	a := &anyField{observer: observer}
	a.StoreSlot(*cell)
	*cell = storage.View(a)
	return a
}

// Validation guarantees an exact native scalar for each field. The same
// conversion applies to typed host calls and registered interface values.
func hostScalar(t reflect.Type) Kind { return storedArrays[t.Kind()].Slice.Sequence().Elem }

func recordValue(raw Slot, t reflect.Type) reflect.Value {
	v := reflect.New(t).Elem()
	for i, field := range raw.X.(Fields) {
		kind := hostScalar(t.Field(i).Type)
		v.Field(i).Set(reflect.ValueOf(Value{storage.Read(field), kind}.Interface()))
	}
	return v
}

func recordSlot(v reflect.Value, live bool) Slot {
	fields := make(Fields, v.NumField())
	for i := range fields {
		field := v.Field(i)
		if live {
			fields[i] = storage.View(nativeFieldCell{v, i})
		} else {
			fields[i] = scalarSlot(field)
		}
	}
	return Slot{X: fields}
}

// A returned record has live VM fields, but comparisons must use the
// original Go pointer even when separate invocations create the views.
type nativeRecord struct {
	ptr  reflect.Value
	cell Slot
}

func (r *nativeRecord) address(field int) reflect.Value {
	if field == 0 {
		return r.ptr
	}
	return r.ptr.Elem().Field(field - 1).Addr()
}

type nativeFieldCell struct {
	record reflect.Value
	index  int
}

func (c nativeFieldCell) LoadSlot() Slot { return scalarSlot(c.record.Field(c.index)) }
func (c nativeFieldCell) StoreSlot(s Slot) {
	field := c.record.Field(c.index)
	field.Set(reflect.ValueOf(Value{s, hostScalar(field.Type())}.underlyingValue()))
}

// A pointer originally supplied by the host can be returned to that host
// without breaking identity. Value copies never carry these live cells.
func nativeRecordPointer(cell *Slot, typ reflect.Type) reflect.Value {
	if fields, ok := cell.X.(Fields); ok && len(fields) > 0 && fields[0].Kind == storage.ViewKind {
		if c, ok := fields[0].X.(nativeFieldCell); ok && c.record.Type() == typ {
			return c.record.Addr()
		}
	}
	return reflect.Value{}
}
