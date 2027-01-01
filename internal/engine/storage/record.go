package storage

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

// cloneSlots is the single deep-copy path for record storage. Empty record
// fields keep their historical nil representation, while array snapshots
// preserve a non-nil zero-length slice for slice semantics.
func cloneSlots(src []Slot, nilEmpty bool) []Slot {
	if len(src) == 0 && nilEmpty {
		return nil
	}
	out := make([]Slot, len(src))
	copy(out, src)
	detachSlots(out)
	return out
}

// Zero templates contain only nil for scalars and references, Fields for
// records and a backing slice for an array (even when its length is zero).
func (r Fields) HoldsArray() bool {
	if len(r) != 1 || r[0].X == nil {
		return false
	}
	_, record := r[0].X.(Fields)
	return !record
}

func Copy(v Slot) Slot {
	if child, ok := v.X.(Fields); ok {
		v.X = child.Clone()
		return v
	}
	return Read(v)
}

// A plain slot has the same value and storage semantics as a Go assignment.
// References share their targets and ordinary arrays detach on first write.
func plainSlot(v *Slot) bool {
	_, nested := v.X.(Fields)
	return !nested && v.Kind() != ViewKind
}

// Both copy and append already carry over plain slots. Only nested
// fields and live views need independent values in the new backing array.
func detachSlots(a []Slot) {
	for i := range a {
		if !plainSlot(&a[i]) {
			a[i] = Copy(a[i])
		}
	}
}

// All sources have been snapshotted before writing overlapping ranges.
func Assign(dst, src []Slot) {
	for i := range src {
		StoreSlot(&dst[i], &src[i])
	}
}

// CopyRecords preserves field addresses across overlapping copy and append.
// Inspect both sides before writing. Distinct rows can share a live cell.
func CopyRecords(dst, src []Slot) int {
	n := min(len(dst), len(src))
	plain, backward := true, false
	size := 0
	for i := range n {
		x, xok := dst[i].X.(Fields)
		y, yok := src[i].X.(Fields)
		if !xok || !yok || len(x) != len(y) {
			Assign(dst, Snapshot(src[:n]))
			return n
		}
		size += len(y)
		plain = plain && x.plain() && y.plain()
		// Only a destination starting inside the source needs reverse order.
		if i > 0 && &dst[0] == &src[i] {
			backward = true
		}
	}
	if !plain {
		assignFields(dst[:n], src[:n], size)
		return n
	}
	for i := range n {
		if backward {
			i = n - 1 - i
		}
		copy(dst[i].X.(Fields), src[i].X.(Fields))
	}
	return n
}

func (r Fields) plain() bool {
	for i := range r {
		if !plainSlot(&r[i]) {
			return false
		}
	}
	return true
}

// Live cells and nested values need a snapshot. Keep all first-level
// fields in a single buffer, since assignment preserves the row headers.
func assignFields(dst, src []Slot, size int) {
	values := make([]Slot, 0, size)
	for i := range src {
		values = append(values, src[i].X.(Fields)...)
	}
	detachSlots(values)
	for i := range dst {
		row := dst[i].X.(Fields)
		if row.plain() {
			copy(row, values)
		} else {
			Assign(row, values[:len(row)])
		}
		values = values[len(row):]
	}
}

// Read live fields at the comparison point. Array comparisons can read
// an existing view directly without copying its elements.
func (r Fields) ComparisonField(i int) *Slot {
	return comparisonField(&r[i])
}

func comparisonField(field *Slot) *Slot {
	if field.Kind() != ViewKind {
		return field
	}
	if _, array := arrayElements(*field); array {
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
			if !equalNumericFields(&x[j], &y[j], floating) {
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

func equalNumericFields(a, b *Slot, floating bool) bool {
	if (a.Kind()|b.Kind())&ViewKind != 0 {
		return equalLiveNumbers(a, b, floating)
	}
	return equalNumericValues(*a, *b, floating)
}

func equalLiveNumbers(a, b *Slot, floating bool) bool {
	return equalNumericValues(Read(*a), Read(*b), floating)
}

func equalNumericValues(a, b Slot, floating bool) bool {
	if floating {
		return a.Float() == b.Float()
	}
	return a.I == b.I
}

func recordElements(v *Slot) []Slot {
	data, _ := arrayElements(*v)
	return data.([]Slot)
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
	if n < 0 || n > l.Limit {
		panic("record sequence exceeds slot limit")
	}
}

func (l Layout) initialize(a []Slot) {
	if len(a) == 0 {
		return
	}
	slot := l.Zero
	zero, record := slot.X.(Fields)
	width := len(zero)
	if width == 0 {
		// Empty records use typed nil fields. Arrays already copy on write.
		if record {
			slot.X = zero.Clone()
		}
		for i := range a {
			Load(&a[i], &slot)
		}
		return
	}

	// Limit what a field address can retain to a small block or one wide row.
	const batchSlots = 16
	batchRows := max(1, batchSlots/width)
	var buf Fields
	for i := range a {
		if len(buf) == 0 {
			buf = make(Fields, min(batchRows, len(a)-i)*width)
		}
		row := buf[:width:width] // A row cannot grow into the next one.
		buf = buf[width:]
		copy(row, zero)
		detachSlots(row)
		slot.X = row
		a[i] = slot
	}
}

// Clear preserves existing field addresses and array views.
func (l Layout) Clear(a []Slot) {
	for i := range a {
		StoreSlot(&a[i], &l.Zero)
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
	return l.grow(a, n, values, false)
}

// AppendSlice uses the same overlap rules as copy when writing in place.
// When growing, the new backing array itself holds the snapshot.
func (l Layout) AppendSlice(a, src []Slot) []Slot {
	if len(src) <= cap(a)-len(a) {
		out := a[:len(a)+len(src)]
		CopyRecords(out[len(a):], src)
		return out
	}
	return l.grow(a, len(a)+len(src), src, true)
}

// Grow preserves the old contents up to capacity, including any elements
// hidden by reslicing. Each record in the new backing array owns its fields.
func (l Layout) Grow(a []Slot, extra int) []Slot {
	l.CheckCapacity(len(a) + extra)
	if extra <= cap(a)-len(a) {
		return a
	}
	return l.grow(a[:cap(a)], len(a)+extra, nil, false)[:len(a)]
}

func (l Layout) grow(a []Slot, n int, values []Slot, detachValues bool) []Slot {
	l.CheckCapacity(n)
	// Only Grow passes the entire old capacity. Append may read up to len(a).
	out := append(a, make([]Slot, n-len(a))...)
	out = out[:n:min(cap(out), l.Limit)]
	detachSlots(out[:len(a)])
	copy(out[len(a):], values)
	if detachValues {
		detachSlots(out[len(a) : len(a)+len(values)])
	}
	l.initialize(out[len(a)+len(values) : cap(out)])
	return out
}
