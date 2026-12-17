package engine

import (
	"math"
	"slices"
	"unicode/utf8"
)

// Keep the operands, not the compiler or an address into its AST. Both
// fresh and reloaded code bind one typed operation before execution.
type SequenceCall struct {
	Kind                    Kind
	Op                      string
	Dst, Src, Lo, Hi, Limit Reg
	Full, Spread            bool
	Args                    []Reg
	Shape                   *RecordShape `ixb:"-"`
}

func (c *SequenceCall) bind() func([]Slot) {
	d, x := c.Dst, c.Src
	if c.Kind == Text {
		return func(r []Slot) { r[d].Text = r[x].Text[r[c.Lo].I:r[c.Hi].I] }
	}
	switch c.Op {
	case "address":
		return c.Kind.Sequence().Address(d, x, c.Lo)
	case "copyString":
		y := c.Args[0]
		return func(r []Slot) { r[d].I = copy(sliceOf[byte](r[x].X), r[y].Text) }
	case "appendString":
		y := c.Args[0]
		return func(r []Slot) {
			a, s := sliceOf[byte](r[x].X), r[y].Text
			checkGrowth(a, len(s))
			r[d].X = append(a, s...)
		}
	}
	return c.Kind.Sequence().call(c)
}

func (c *SequenceCall) valid(n int) bool {
	if int(c.Dst) >= n || int(c.Src) >= n || (!c.Kind.IsSlice() && c.Kind != Text) {
		return false
	}
	for _, a := range c.Args {
		if int(a) >= n {
			return false
		}
	}
	if c.Op == "slice" {
		return int(c.Lo) < n && int(c.Hi) < n && (!c.Full || int(c.Limit) < n && c.Kind != Text)
	}
	if c.Op == "address" {
		return int(c.Lo) < n && c.Kind.Sequence().Address != nil
	}
	if c.Kind == Text || c.Kind.RecordSequence() && (c.Shape == nil || c.Kind == ArraySlice && !c.Shape.Zero.holdsArray()) {
		return false
	}
	switch c.Op {
	case "copyString", "appendString":
		return c.Kind == ByteSlice && len(c.Args) == 1
	case "clear":
		return len(c.Args) == 0
	case "copy":
		return len(c.Args) == 1
	case "append":
		return !c.Spread || len(c.Args) == 1
	}
	return false
}

func SliceLimit(bytes bool) int {
	if bytes {
		return maxByteLength
	}
	return MaxElements
}

func checkGrowth[T any](s []T, extra int) {
	_, bytes := any(s).([]byte)
	if extra <= SliceLimit(bytes)-len(s) {
		return
	}
	// Empty elements consume no backing storage, but the length must fit int.
	if _, empty := any(s).([]struct{}); !empty {
		panic("slice length exceeds limit")
	}
	if extra > math.MaxInt-len(s) {
		panic(arrayError("len out of range"))
	}
}

func typedSlice[T any](c *SequenceCall, get func(Slot) T) func([]Slot) {
	d, x := c.Dst, c.Src
	switch c.Op {
	case "slice":
		if c.Full {
			return func(r []Slot) { r[d].X = sliceOf[T](r[x].X)[r[c.Lo].I:r[c.Hi].I:r[c.Limit].I] }
		}
		return func(r []Slot) { r[d].X = sliceOf[T](r[x].X)[r[c.Lo].I:r[c.Hi].I] }
	case "clear":
		return func(r []Slot) { clear(sliceOf[T](r[x].X)) }
	case "copy":
		y := c.Args[0]
		return func(r []Slot) { r[d].I = copy(sliceOf[T](r[x].X), sliceOf[T](r[y].X)) }
	case "append":
		if c.Spread {
			y := c.Args[0]
			return func(r []Slot) {
				a, b := sliceOf[T](r[x].X), sliceOf[T](r[y].X)
				checkGrowth(a, len(b))
				r[d].X = append(a, b...)
			}
		}
		return func(r []Slot) {
			a := sliceOf[T](r[x].X)
			checkGrowth(a, len(c.Args))
			a = slices.Grow(a, len(c.Args))
			for _, arg := range c.Args {
				a = append(a, get(r[arg]))
			}
			r[d].X = a
		}
	}
	panic("invalid slice operation")
}

// The element representation is fixed at compile time, including for nil
// slices, where there is no backing array to discover it from.
type sequenceCodes struct {
	Length, Capacity, Make, Get, Set, NilTest, Append Opcode
}

type elementAddress func(Reg, Reg, Reg) func([]Slot)

type SequenceOps struct {
	sequenceCodes
	Elem    Kind
	zero    any
	Address elementAddress
	call    func(*SequenceCall) func([]Slot)
	assign  func(any, int, Slot)
	array   *arrayOps
	Step    func([]Slot, Instruction)
}

// All typed slices share the element-address operation. Strings remain read-only.
var sequences = [...]SequenceOps{
	Text:           {sequenceCodes: sequenceCodes{Length: opLenS, Get: opStringByte}},
	Integers:       sequence(Integer, opLenI, integerValue[int]),
	floats:         sequence(Floating, opLenF, func(s Slot) float64 { return s.F }),
	ByteSlice:      sequence(ByteKind, opLenByte, integerValue[byte]),
	RuneSlice:      sequence(RuneKind, opLenRune, integerValue[rune]),
	stringSlice:    sequence(Text, opLenString, func(s Slot) string { return s.Text }),
	boolSlice:      sequence(Boolean, opLenBool, func(s Slot) bool { return s.B }),
	AnySlice:       objectSequence(AnyKind),
	interfaceSlice: objectSequence(InterfaceKind),
	errorSlice:     objectSequence(ErrorKind),
	FunctionSlice:  objectSequence(Callable),
	int8Slice:      integralSequence[int8](Int8Kind),
	int16Slice:     integralSequence[int16](Int16Kind),
	int64Slice:     integralSequence[int64](Int64Kind),
	uintSlice:      integralSequence[uint](UintKind),
	Uint16Slice:    integralSequence[uint16](Uint16Kind),
	uint32Slice:    integralSequence[uint32](Uint32Kind),
	uint64Slice:    integralSequence[uint64](Uint64Kind),
	uintptrSlice:   integralSequence[uintptr](UintptrKind),
	float32Slice:   indirectSequence(Float32Kind, func(s Slot) float32 { return float32(s.F) }, func(s *Slot, v float32) { s.F = float64(v) }),

	complex64Slice:  complexSequence[complex64](Complex64Kind),
	complex128Slice: complexSequence[complex128](Complex128Kind),

	recordSlice: recordSequence(Structure),
	ArraySlice:  recordSequence(ArrayKind),
	emptySlice:  indirectSequence(EmptyRecord, func(Slot) struct{} { return struct{}{} }, func(s *Slot, _ struct{}) { *s = Slot{X: Fields{}} }),
	// A pointer's field offset and a map's key kind travel with the payload.
	ReferenceSlice: indirectSequence(ReferenceKind, func(s Slot) Slot { return s }, func(s *Slot, v Slot) { *s = v }),
}

// Nonempty interfaces and closures use the same payload operations as
// any, but have distinct kinds and cannot cross the host boundary.
func objectSequence(elem Kind) SequenceOps {
	return sequence(elem, opLenAny, func(s Slot) any { return s.X })
}

func sequence[T comparable](elem Kind, base Opcode, get func(Slot) T) SequenceOps {
	return SequenceOps{
		sequenceCodes: sequenceCodes{Length: base},
		Elem:          elem, zero: []T(nil), array: arrayOf[T](), Address: sliceAddress[T],
		call:   func(c *SequenceCall) func([]Slot) { return typedSlice(c, get) },
		assign: func(a any, i int, s Slot) { a.([]T)[i] = get(s) },
	}
}

// Build all reverse lookups once. The element and its backing []T are
// defined together, including the typed nil exposed at the host boundary.
func init() {
	for k := range sequences {
		seq := &sequences[k]
		if seq.Elem == Void {
			continue
		}
		base := seq.Length
		if seq.Step != nil {
			base = OpSequence + Opcode(k)*SeqStride
		}
		seq.sequenceCodes = sequenceCodes{
			base + seqLen, base + seqCap, base + seqMake, base + seqGet,
			base + seqSet, base + seqNil, base + seqAppend,
		}
		a := seq.array
		a.Slice = Kind(k)
		if seq.Elem == ReferenceKind {
			// Pointers share []slot storage and its borrow operation with records.
			arrayTypes[PointerKind] = a
		}
		arrayTypes[seq.Elem] = a
		if !Kind(k).slotSlice() {
			storedArrays[a.elem.Kind()] = a
		}
	}
}

func (k Kind) RecordSequence() bool { return k == recordSlice || k == ArraySlice }

func (k Kind) slotSlice() bool { return k == ReferenceSlice || k.RecordSequence() }

func (k Kind) IsSlice() bool {
	return k < Kind(len(sequences)) && sequences[k].Make != 0
}

func (k Kind) SequenceKind() Kind {
	if k.IsArray() {
		return k.ArraySlice()
	}
	return k
}

func (k Kind) Sequence() *SequenceOps {
	k = k.SequenceKind()
	if k != Text && !k.IsSlice() {
		panic("invalid sequence type")
	}
	return &sequences[k]
}

func sliceAddress[T any](dst, src, index Reg) func([]Slot) {
	return func(r []Slot) { r[dst] = Slot{X: &sliceOf[T](r[src].X)[r[index].I]} }
}

func sliceOf[T any](x any) []T {
	v, _ := x.([]T)
	return v
}

func appendSlice[T any](x any, v T) []T {
	s := sliceOf[T](x)
	checkGrowth(s, 1)
	return append(s, v)
}

func integerString(n int) string {
	if n > utf8.MaxRune || n < 0 {
		return string(utf8.RuneError)
	}
	return string(rune(n))
}

type integral interface {
	int | int8 | int16 | int32 | int64 | uint | uint8 | uint16 | uint32 | uint64 | uintptr
}

func integerValue[T integral](s Slot) T { return T(s.I) }

func integralSequence[T integral](elem Kind) SequenceOps {
	return indirectSequence(elem, integerValue[T], func(s *Slot, v T) { s.I = int(v) })
}

func complexSequence[T complex64 | complex128](elem Kind) SequenceOps {
	return indirectSequence(elem, func(s Slot) T { return T(readComplex(&s)) }, func(s *Slot, v T) { *s = ComplexSlot(complex128(v)) })
}

// Leave common slice instructions in the direct dispatch loop. Other elements
// share one opcode range, without a fourth register or extra instructions.
const (
	seqLen Opcode = iota
	seqCap
	seqMake
	seqGet
	seqSet
	seqNil
	seqAppend
	SeqStride Opcode = 8
)

func indirectSequence[T comparable](elem Kind, read func(Slot) T, write func(*Slot, T)) SequenceOps {
	ops := sequence(elem, 0, read)
	ops.Step = func(r []Slot, in Instruction) {
		d, x, y := &r[in.D], &r[in.A], &r[in.B]
		switch (in.Op - OpSequence) % SeqStride {
		case seqLen:
			d.I = len(sliceOf[T](x.X))
		case seqCap:
			d.I = cap(sliceOf[T](x.X))
		case seqMake:
			if y.I > MaxElements && elem != EmptyRecord {
				panic("slice capacity exceeds limit")
			}
			d.X = make([]T, x.I, y.I)
		case seqGet:
			write(d, sliceOf[T](x.X)[y.I])
		case seqSet:
			sliceOf[T](d.X)[x.I] = read(*y)
		case seqNil:
			d.B = sliceOf[T](x.X) == nil
		case seqAppend:
			d.X = appendSlice(x.X, read(*y))
		default:
			panic("invalid sequence opcode")
		}
	}
	return ops
}

func runSequence(r []Slot, in Instruction) {
	i := (in.Op - OpSequence) / SeqStride
	if int(i) >= len(sequences) || sequences[i].Step == nil {
		panic("invalid opcode")
	}
	sequences[i].Step(r, in)
}

func copySlot(v Slot) Slot {
	if child, ok := v.X.(Fields); ok {
		v.X = child.clone()
		return v
	}
	return readStorage(v)
}

func copySlots(dst, src []Slot) {
	for i, v := range src {
		dst[i] = copySlot(v)
	}
}

func (s *RecordShape) MaxElements() int { return MaxSlots / (1 + s.Slots) }

func (s *RecordShape) capacity(n int) int {
	limit := s.MaxElements()
	if n > limit {
		panic("record sequence exceeds slot limit")
	}
	return limit
}

func (s *RecordShape) element(elem Kind) Slot {
	if elem == ArrayKind {
		return s.Zero[0]
	}
	return Slot{X: s.Zero}
}

func (s *RecordShape) initialize(a []Slot, elem Kind) {
	value := s.element(elem)
	for i := range a {
		a[i] = copySlot(value)
	}
}

func (s *RecordShape) makeRecords(n, capacity int, elem Kind) []Slot {
	s.capacity(capacity)
	a := make([]Slot, n, capacity)
	s.initialize(a[:capacity], elem)
	return a
}

func recordSequence(elem Kind) SequenceOps {
	ops := indirectSequence(elem, func(v Slot) Slot { return v }, func(d *Slot, v Slot) { *d = copySlot(v) })
	step := ops.Step
	ops.Step = func(r []Slot, in Instruction) {
		switch (in.Op - OpSequence) % SeqStride {
		case seqMake:
			d := &r[in.D]
			d.X = d.X.(*RecordShape).makeRecords(r[in.A].I, r[in.B].I, elem)
		case seqSet:
			a := sliceOf[Slot](r[in.D].X)
			storeStorage(&a[r[in.A].I], r[in.B])
		default:
			step(r, in)
		}
	}
	ops.call = func(c *SequenceCall) func([]Slot) { return recordSliceCall(c, elem) }
	ops.array.borrow = borrowSlots
	ops.array.convert = convertRecords
	return ops
}

func recordSliceCall(c *SequenceCall, elem Kind) func([]Slot) {
	d, x := c.Dst, c.Src
	switch c.Op {
	case "slice":
		return typedSlice(c, copySlot)
	case "clear":
		zero := c.Shape.element(elem)
		return func(r []Slot) {
			a := sliceOf[Slot](r[x].X)
			for i := range a {
				storeStorage(&a[i], zero)
			}
		}
	case "copy":
		y := c.Args[0]
		return func(r []Slot) {
			a, b := sliceOf[Slot](r[x].X), sliceOf[Slot](r[y].X)
			n := min(len(a), len(b))
			assignSlots(a, slotSnapshot(b[:n]))
			r[d].I = n
		}
	case "append":
		return func(r []Slot) {
			var values []Slot
			if c.Spread {
				values = slotSnapshot(sliceOf[Slot](r[c.Args[0]].X))
			} else {
				values = make([]Slot, len(c.Args))
				for i, arg := range c.Args {
					values[i] = copySlot(r[arg])
				}
			}
			r[d].X = c.Shape.appendRecords(sliceOf[Slot](r[x].X), values, elem)
		}
	}
	panic("invalid record slice operation")
}

// A growing append owns new records, including a zero value for all spare
// capacity. In-place writes retain the addresses of existing array fields.
func (s *RecordShape) appendRecords(a, values []Slot, elem Kind) []Slot {
	n := len(a) + len(values)
	if n <= cap(a) {
		assignSlots(a[len(a):n], values)
		return a[:n]
	}
	limit := s.capacity(n)
	out := slices.Grow(a, len(values))
	out = out[:n:min(cap(out), limit)]
	copySlots(out, a)
	copy(out[len(a):], values)
	s.initialize(out[n:cap(out)], elem)
	return out
}

// All sources have been snapshotted before writing overlapping ranges.
func assignSlots(dst, src []Slot) {
	for i, v := range src {
		storeStorage(&dst[i], v)
	}
}
