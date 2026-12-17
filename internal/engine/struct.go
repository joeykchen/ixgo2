package engine

import "reflect"

// Only embedded value storage is copied recursively. Pointers, maps and
// slice headers are shared. Arrays already use copy-on-write storage.
type Fields []Slot

func (r Fields) clone() Fields {
	// Empty structs have no fields to copy. A typed nil record boxes
	// without a header allocation. The variable still owns its address.
	if len(r) == 0 {
		return nil
	}
	return slotSnapshot(r)
}

// Records and arrays of records share value copy semantics. Arrays need a
// non-nil snapshot even at length zero, since slicing one yields a non-nil slice.
func slotSnapshot(src []Slot) []Slot {
	out := make([]Slot, len(src))
	copySlots(out, src)
	return out
}

type RecordShape struct {
	Zero  Fields
	Slots int
}

// A global keeps its declared storage class even if it has no exported name.
// Records are cloned for each instance. Arrays share immutable templates
// until an indexed write or a live view requires private storage.
type globalTemplate struct {
	Kind  Kind
	shape *RecordShape
	zero  Slot
}

func (c *Code) AddAggregate(index Reg, k Kind, shape *RecordShape) {
	if c.Aggregates == nil {
		c.Aggregates = make(map[Reg]globalTemplate)
	}
	c.Aggregates[index] = globalTemplate{k, shape, k.templateSlot(shape)}
}

// The template is always immutable, including nested records inside arrays.
func (k Kind) templateSlot(shape *RecordShape) Slot {
	if k == Structure {
		return Slot{X: shape.Zero}
	}
	if k.RecordArray() {
		return Slot{X: shape.Template(k)}
	}
	return Slot{X: k.zeroArray()}
}

// A failed assertion, reflect.New and a missing collection entry must all
// produce the same zero value without exposing a shared mutable record.
func (k Kind) ZeroSlot(shape *RecordShape) Slot {
	switch {
	case k == Structure:
		return Slot{X: shape.Zero.clone()}
	case k.IsArray():
		return k.templateSlot(shape)
	}
	return Slot{}
}

func (k Kind) validArray() bool {
	elem := k.ArrayElem()
	return elem.ArrayOps() != nil && k.ArrayLen() <= SliceLimit(elem == ByteKind)
}

func (r Fields) holdsArray() bool {
	if len(r) != 1 {
		return false
	}
	t := reflect.TypeOf(r[0].X)
	return t != nil && t.Kind() == reflect.Slice && t != reflect.TypeFor[Fields]()
}

func (s *RecordShape) validArray(k Kind) bool {
	return k.ArrayLen() <= s.MaxElements() && (k.ArrayElem() != ArrayKind || k.ArrayLen() == 0 || s.Zero.holdsArray())
}

type RecordZero struct {
	Dst     Reg
	Kind    Kind
	Shape   *RecordShape `ixb:"-"`
	Missing bool
}

func (c *RecordZero) valid(n int) bool {
	if int(c.Dst) >= n {
		return false
	}
	if c.Kind == Structure {
		return c.Shape != nil && !c.Missing
	}
	if !c.Kind.validArray() {
		return false
	}
	if !c.Kind.RecordArray() {
		return c.Missing && c.Shape == nil
	}
	return c.Shape != nil && c.Shape.validArray(c.Kind)
}

func (c *RecordZero) bind() func([]Slot) {
	dst := c.Dst
	zero := c.Kind.templateSlot(c.Shape)
	if c.Kind == Structure || c.Missing {
		return func(r []Slot) {
			if r[dst].X == nil {
				r[dst] = copySlot(zero)
			}
		}
	}
	return func(r []Slot) { r[dst] = zero }
}

// Array operands only carry the storage class of an element. Nested values
// retain their zero layout separately, just as records do.
func (k Kind) ShapedElement() bool { return k == Structure || k == ArrayKind }

func (k Kind) RecordArray() bool { return k.ArrayElem().ShapedElement() }

// Ordinary arrays are immutable until an address or a write exposes their
// elements. A single immutable zero record can fill the whole template.
func (s *RecordShape) Template(k Kind) []Slot {
	a := make([]Slot, k.ArrayLen())
	if len(a) == 0 {
		return a
	}
	zero := s.element(k.ArrayElem())
	for i := range a {
		a[i] = zero
	}
	return a
}

type sharedSlots []Slot

func (a sharedSlots) elements() any { return []Slot(a) }

func (a sharedSlots) address() any { return (*[0]Slot)(a) }

func (a sharedSlots) load() Slot { return Slot{X: slotSnapshot(a)} }

func (a sharedSlots) store(x Slot) { assignSlots(a, x.X.([]Slot)) }

func borrowSlots(dst *Slot) any {
	a := slotSnapshot(dst.X.([]Slot))
	*dst = viewSlot(sharedSlots(a))
	return a
}

func convertRecords(dst, src Reg, n int, ptr bool) func([]Slot) {
	return arrayConversion[sharedSlots](dst, src, n, ptr, slotSnapshot)
}

// A balanced key retains element order and comparison short-circuiting.
func arrayKey[T any](a []T, key func(T) any) any {
	switch len(a) {
	case 0:
		return nil
	case 1:
		return key(a[0])
	}
	mid := len(a) / 2
	return [2]any{arrayKey(a[:mid], key), arrayKey(a[mid:], key)}
}
