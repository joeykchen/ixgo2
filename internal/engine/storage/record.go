package storage

import (
	"reflect"
	"slices"
)

// Only embedded value storage is copied recursively. Pointers, maps and
// slice headers are shared. Arrays already use copy-on-write storage.
type Fields []Slot

func (r Fields) Clone() Fields {
	// Empty structs have no fields to copy. A typed nil record boxes
	// without a header allocation. The variable still owns its address.
	return cloneSlots(r, true)
}

// Records and arrays of records share value copy semantics. Arrays need a
// non-nil snapshot even at length zero, since slicing one yields a non-nil slice.
func Snapshot(src []Slot) []Slot {
	return cloneSlots(src, false)
}

func cloneSlots(src []Slot, nilEmpty bool) []Slot {
	if len(src) == 0 && nilEmpty {
		return nil
	}
	out := make([]Slot, len(src))
	copySlots(out, src)
	return out
}

func (r Fields) HoldsArray() bool {
	if len(r) != 1 {
		return false
	}
	t := reflect.TypeOf(r[0].X)
	return t != nil && t.Kind() == reflect.Slice && t != reflect.TypeFor[Fields]()
}

func Copy(v Slot) Slot {
	if child, ok := v.X.(Fields); ok {
		v.X = child.Clone()
		return v
	}
	return Read(v)
}

func copySlots(dst, src []Slot) {
	for _, v := range src {
		if needsDeepCopy(v) {
			copySlotsDeep(dst, src)
			return
		}
	}
	copy(dst, src)
}

func needsDeepCopy(v Slot) bool {
	if v.Kind == ViewKind {
		return true
	}
	_, nested := v.X.(Fields)
	return nested
}

func copySlotsDeep(dst, src []Slot) {
	for i, v := range src {
		dst[i] = Copy(v)
	}
}

// All sources have been snapshotted before writing overlapping ranges.
func Assign(dst, src []Slot) {
	for i := range src {
		StoreSlot(&dst[i], &src[i])
	}
}

// CopyRecords implements copy for potentially overlapping slices.
// Snapshot the source first so writes preserve live destination cells.
func CopyRecords(dst, src []Slot) int {
	n := min(len(dst), len(src))
	Assign(dst, Snapshot(src[:n]))
	return n
}

// Read live fields at the comparison point. Array comparisons can read
// an existing view directly without copying its elements.
func (r Fields) ComparisonField(i int) *Slot {
	return comparisonField(&r[i])
}

func comparisonField(field *Slot) *Slot {
	if field.Kind != ViewKind {
		return field
	}
	if _, array := field.X.(ArrayView); array {
		return field
	}
	value := Read(*field)
	return &value
}

// BindNumericRecordEqual compares only active data. A field may become a
// live cell at any time, so resolve views in declaration order.
func BindNumericRecordEqual(width int, floating bool) func(*Slot, *Slot) bool {
	return func(a, b *Slot) bool {
		x, y := a.X.(Fields)[:width], b.X.(Fields)[:width]
		for j := range width {
			u, v := &x[j], &y[j]
			// ViewKind is the reserved high bit of the tag.
			if (u.Kind|v.Kind)&ViewKind != 0 {
				if !equalLiveNumbers(u, v, floating) {
					return false
				}
			} else if floating && u.F != v.F || !floating && u.I != v.I {
				return false
			}
		}
		return true
	}
}

// EqualNumericRecordArrays keeps the comparator local so it can be
// inlined into the row loop, including when the arrays are live views.
func EqualNumericRecordArrays(a, b *Slot, width int, floating bool) bool {
	equal := BindNumericRecordEqual(width, floating)
	left, right := recordElements(a), recordElements(b)
	for i := range left {
		if !equal(&left[i], &right[i]) {
			return false
		}
	}
	return true
}

func equalLiveNumbers(a, b *Slot, floating bool) bool {
	u, v := Read(*a), Read(*b)
	if floating {
		return u.F == v.F
	}
	return u.I == v.I
}

func recordElements(v *Slot) []Slot {
	if v.Kind != ViewKind {
		return v.X.([]Slot)
	}
	if a, ok := v.X.(ownedRecords); ok {
		return a.Records
	}
	return v.X.(ArrayView).Elements().([]Slot)
}

// Layout describes one record or nested array element. The zero value
// template is immutable, even when many elements share the same template.
type Layout struct {
	Zero  Slot
	Limit int
}

// Each element needs one slot for the value itself plus all embedded fields.
func RecordLimit(slots int) int { return MaxSlots / (1 + slots) }

func NewLayout(zero Slot, slots int) Layout {
	return Layout{Zero: zero, Limit: RecordLimit(slots)}
}

func (l Layout) CheckCapacity(n int) {
	l.checkLength(n)
}

func (l Layout) checkLength(n int) {
	if n < 0 || n > l.Limit {
		panic("record sequence exceeds slot limit")
	}
}

func (l Layout) initialize(a []Slot) {
	for i := range a {
		a[i] = Copy(l.Zero)
	}
}

func (l Layout) Make(n, capacity int) []Slot {
	l.CheckCapacity(capacity)
	a := make([]Slot, n, capacity)
	l.initialize(a[:capacity])
	return a
}

// A growing append owns new records, including a zero value for all spare
// capacity. In-place writes retain the addresses of existing array fields.
// The caller owns an independent snapshot of values.
func (l Layout) Append(a, values []Slot) []Slot {
	n := len(a) + len(values)
	if n <= cap(a) {
		Assign(a[len(a):n], values)
		return a[:n]
	}
	return l.grow(a, n, values)
}

// Grow preserves the old contents up to capacity, including any elements
// hidden by reslicing. Each record in the new backing array owns its fields.
func (l Layout) Grow(a []Slot, extra int) []Slot {
	if extra < 0 {
		panic("record sequence exceeds slot limit")
	}
	l.checkLength(len(a) + extra)
	if extra <= cap(a)-len(a) {
		return a
	}
	return l.grow(a[:cap(a)], len(a)+extra, nil)[:len(a)]
}

func (l Layout) grow(a []Slot, n int, values []Slot) []Slot {
	l.CheckCapacity(n)
	out := slices.Grow(a, n-len(a))
	out = out[:n:min(cap(out), l.Limit)]
	copySlots(out, a)
	copy(out[len(a):], values)
	l.initialize(out[len(a)+len(values) : cap(out)])
	return out
}
