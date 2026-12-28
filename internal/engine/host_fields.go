package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// Register-relative addresses and native pointers have no stable VM cell.
func stableCell(addr Slot) *Slot {
	switch pointerOwner(addr.X).(type) {
	case *Slot, *heapObject, *nativeRecord:
		return resolvePointer(nil, addr.X, addr.I)
	}
	return nil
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
	if !p.initialized() || p.typ.Pointer == Void || p.value.I < 0 {
		return nil
	}
	cell := stableCell(p.value)
	if cell == nil {
		if p.value.I == 0 {
			return sharedScalar(elementPointer(p.value.X))
		}
		return nil
	}
	if p.typ.Pointer == AnyKind && p.value.I > 0 {
		return anyFieldAddress(cell)
	}
	return scalarAddress(cell, p.typ.Pointer)
}

// A host callback and GlobalAddr must keep the first published address.
func scalarAddress(cell *Slot, typ Kind) any {
	if cell.Kind() == storage.ViewKind {
		switch s := cell.X.(type) {
		case *storage.Scalar[int]:
			return s.Address()
		case *boolCell, *stringCell, *floatCell:
			return s.(sharedCell).nativePtr()
		}
		return nil
	}
	switch typ {
	case Integer:
		return &cell.I
	case Text:
		return shareCell(cell, new(stringCell))
	case Floating:
		return shareCell(cell, new(floatCell))
	case Boolean:
		return shareCell(cell, new(boolCell))
	case AnyKind:
		return &cell.X
	}
	return nil
}

func sharedScalar(v any) any {
	switch k, zero := scalarPointer(v); k {
	case Integer, Boolean, Text, Floating, AnyKind:
		if !zero {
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
	if p.typ.Pointer != AnyKind {
		return nil
	}
	return stableCell(p.value)
}

func WatchValue[T any](f CallFrame, i int) *T {
	cell := f.watchCell(i)
	if cell == nil {
		return nil
	}
	if cell.Kind() != storage.ViewKind {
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
	if cell.Kind() == storage.ViewKind {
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

// Box a pending typed update once, at the first ordinary read. An assignment
// replaces the snapshot and keeps the published mirror address stable.
func (a *anyField) snapshot() *Slot {
	if a.value.Kind() == storage.ViewKind {
		a.value = storage.Read(a.value)
	}
	return &a.value
}

func (a *anyField) LoadSlot() Slot { return *a.snapshot() }
func (a *anyField) StoreSlot(v Slot) {
	a.value = Slot{X: v.X}
	if a.observer != nil {
		a.observer.Store(Value{v, AnyKind}.Interface())
	}
}

// Both scalar calls and class mounts must respect a previous watch or
// typed binding. A raw write would bypass the owner of that storage.
func anyFieldAddress(cell *Slot) any {
	if a := shareAnyField(cell, nil); a != nil && a.observer == nil {
		return &a.value.X
	}
	return nil
}

func shareAnyField(cell *Slot, observer AnyObserver) *anyField {
	if cell == nil {
		return nil
	}
	if cell.Kind() == storage.ViewKind {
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
func hostScalar(t reflect.Type) Kind { return scalarKinds[t.Kind()] }

func recordValue(raw Slot, t reflect.Type) reflect.Value {
	v := reflect.New(t).Elem()
	for i, field := range raw.X.(Fields) {
		typ := t.Field(i).Type
		value := reflect.ValueOf(Value{storage.Read(field), hostScalar(typ)}.Interface())
		if value.Type() != typ {
			value = value.Convert(typ)
		}
		v.Field(i).Set(value)
	}
	return v
}

func recordSnapshot(v reflect.Value) Slot {
	fields := make(Fields, v.NumField())
	for i := range fields {
		fields[i] = scalarSlot(v.Field(i))
	}
	return Slot{X: fields}
}

// A returned record has live VM fields, but comparisons must use the
// original Go pointer even when separate invocations create the views.
type nativeRecord struct {
	ptr  reflect.Value
	cell Slot
}

func newNativeRecord(ptr reflect.Value) *nativeRecord {
	v := ptr.Elem()
	fields := make(Fields, v.NumField())
	for i := range fields {
		fields[i] = storage.View(nativeFieldCell{v.Field(i)})
	}
	return &nativeRecord{ptr: ptr, cell: Slot{X: fields}}
}

type nativeFieldCell struct{ field reflect.Value }

func (c nativeFieldCell) LoadSlot() Slot { return scalarSlot(c.field) }
func (c nativeFieldCell) StoreSlot(s Slot) {
	c.field.Set(reflect.ValueOf(Value{s, hostScalar(c.field.Type())}.underlyingValue()))
}
