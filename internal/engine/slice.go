package engine

import (
	"math"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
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
	seq := c.Kind.Sequence()
	if c.Op == "slice" {
		slice := seq.slice
		return func(r []Slot) { slice(r, c) }
	}
	if c.Kind.RecordSequence() {
		return recordSliceCall(c, seq.Elem)
	}
	in := Instruction{D: d, A: x}
	switch c.Op {
	case "clear":
		in.Op = seqClear
	case "copy":
		in.Op, in.B = seqCopy, c.Args[0]
	case "append":
		if !c.Spread {
			extend := seq.extend
			return func(r []Slot) { extend(r, c) }
		}
		in.Op, in.B = seqSpread, c.Args[0]
	default:
		panic("invalid slice operation")
	}
	step := seq.step
	return func(r []Slot) { step(r, in) }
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
	if c.Kind == Text || c.Kind.RecordSequence() && (c.Shape == nil || c.Kind == ArraySlice && !c.Shape.Zero.HoldsArray()) {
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

// Go's gc runtime uses at most 48 heap address bits. Distinguish requests
// that cannot fit even there from otherwise valid sizes beyond the VM quota.
// Only the failure path needs the width of a nonempty element.
func maxMakeLen[T any]() uint64 {
	const maxBytes = min(uint64(1)<<48, uint64(^uintptr(0)))
	return maxBytes / uint64(reflect.TypeFor[T]().Size())
}

func checkMakeSlice(n, capacity int, elem Kind) {
	if elem == EmptyRecord || elem == ByteKind && capacity <= maxByteLength {
		return
	}
	const maxBytes = min(uint64(1)<<48, uint64(^uintptr(0)))
	limit := maxBytes / uint64(elem.ArrayOps().elem.Size())
	if n < 0 || uint64(n) > limit {
		panic(storage.BoundsError("makeslice: len out of range"))
	}
	if n > capacity || uint64(capacity) > limit {
		panic(storage.BoundsError("makeslice: cap out of range"))
	}
	panic("slice capacity exceeds limit")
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
		panic(storage.BoundsError("len out of range"))
	}
}

// Private variants use the same operands as simple sequence instructions.
// They are bound from operation plans and have no image opcodes.
const (
	seqClear Opcode = seqCount + iota
	seqCopy
	seqSpread
)

// The element representation is fixed at compile time, including for nil
// slices, where there is no backing array to discover it from.
type SequenceOps struct {
	sequenceCodes
	Elem          Kind
	zero          any
	Address       elementAddress
	slice, extend func([]Slot, *SequenceCall)
	assign        func(any, int, Slot)
	array         *arrayOps
	step          func([]Slot, Instruction)
}

type elementAddress func(Reg, Reg, Reg) func([]Slot)

// All typed slices share the element-address operation. Strings remain read-only.
var sequences = [...]SequenceOps{
	Text:           {sequenceCodes: sequenceCodes{Length: opLenS, Get: opStringByte}},
	Integers:       integralSequence[int](Integer, directI),
	floats:         sequence(Floating, directF, func(s Slot) float64 { return s.F }, func(s *Slot, v float64) { s.F = v }),
	ByteSlice:      integralSequence[byte](ByteKind, directByte),
	RuneSlice:      integralSequence[rune](RuneKind, directRune),
	stringSlice:    sequence(Text, directString, func(s Slot) string { return s.Text }, func(s *Slot, v string) { s.Text = v }),
	boolSlice:      sequence(Boolean, directBool, func(s Slot) bool { return s.B }, func(s *Slot, v bool) { s.B = v }),
	AnySlice:       objectSequence(AnyKind),
	interfaceSlice: objectSequence(InterfaceKind),
	errorSlice:     objectSequence(ErrorKind),
	FunctionSlice:  objectSequence(Callable),
	int8Slice:      integralSequence[int8](Int8Kind, 0),
	int16Slice:     integralSequence[int16](Int16Kind, 0),
	int64Slice:     integralSequence[int64](Int64Kind, 0),
	uintSlice:      integralSequence[uint](UintKind, 0),
	Uint16Slice:    integralSequence[uint16](Uint16Kind, 0),
	uint32Slice:    integralSequence[uint32](Uint32Kind, 0),
	uint64Slice:    integralSequence[uint64](Uint64Kind, 0),
	uintptrSlice:   integralSequence[uintptr](UintptrKind, 0),
	float32Slice:   sequence(Float32Kind, 0, func(s Slot) float32 { return float32(s.F) }, func(s *Slot, v float32) { s.F = float64(v) }),

	complex64Slice:  complexSequence[complex64](Complex64Kind),
	complex128Slice: complexSequence[complex128](Complex128Kind),

	recordSlice: recordSequence(Structure),
	ArraySlice:  recordSequence(ArrayKind),
	emptySlice:  sequence(EmptyRecord, 0, func(Slot) struct{} { return struct{}{} }, func(s *Slot, _ struct{}) { *s = Slot{X: Fields{}} }),
	// A pointer's field offset and a map's key kind travel with the payload.
	ReferenceSlice: sequence(ReferenceKind, 0, func(s Slot) Slot { return s }, func(s *Slot, v Slot) { *s = v }),
}

// Nonempty interfaces and closures use the same payload operations as
// any, but have distinct kinds and cannot cross the host boundary.
func objectSequence(elem Kind) SequenceOps {
	return sequence(elem, directAny, func(s Slot) any { return s.X }, func(s *Slot, v any) { s.X = v })
}

func sequence[T comparable](elem Kind, base Opcode, read func(Slot) T, write func(*Slot, T)) SequenceOps {
	ops := SequenceOps{
		sequenceCodes: sequenceCodes{Length: base},
		Elem:          elem, zero: []T(nil), array: arrayOf[T](), Address: sliceAddress[T],
		assign: func(a any, i int, s Slot) { a.([]T)[i] = read(s) },
	}
	ops.slice = func(r []Slot, c *SequenceCall) {
		x := r[c.Src].X
		a, ok := x.([]T)
		lo, hi := r[c.Lo].I, r[c.Hi].I
		switch {
		case c.Full:
			r[c.Dst].X = a[lo:hi:r[c.Limit].I]
		case ok && lo == 0 && hi == len(a):
			r[c.Dst].X = x
		default:
			r[c.Dst].X = a[lo:hi]
		}
	}
	ops.extend = func(r []Slot, c *SequenceCall) {
		a := sliceOf[T](r[c.Src].X)
		n := len(a)
		checkGrowth(a, len(c.Args))
		a = slices.Grow(a, len(c.Args))[:n+len(c.Args)]
		for i, arg := range c.Args {
			a[n+i] = read(r[arg])
		}
		r[c.Dst].X = a
	}
	ops.step = func(r []Slot, in Instruction) {
		d, x := &r[in.D], &r[in.A]
		switch in.Op {
		case seqLen:
			d.I = len(sliceOf[T](x.X))
		case seqCap:
			d.I = cap(sliceOf[T](x.X))
		case seqMake:
			n, capacity := x.I, r[in.B].I
			if capacity > MaxElements {
				checkMakeSlice(n, capacity, elem)
			}
			d.X = make([]T, n, capacity)
		case seqGet:
			write(d, sliceOf[T](x.X)[r[in.B].I])
		case seqSet:
			sliceOf[T](d.X)[x.I] = read(r[in.B])
		case seqNil:
			d.B = sliceOf[T](x.X) == nil
		case seqAppend:
			s := sliceOf[T](x.X)
			checkGrowth(s, 1)
			d.X = append(s, read(r[in.B]))
		case seqClear:
			clear(sliceOf[T](x.X))
		case seqCopy:
			d.I = copy(sliceOf[T](x.X), sliceOf[T](r[in.B].X))
		case seqSpread:
			a, b := sliceOf[T](x.X), sliceOf[T](r[in.B].X)
			checkGrowth(a, len(b))
			d.X = append(a, b...)
		default:
			panic("invalid sequence opcode")
		}
	}
	return ops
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
		if base == 0 {
			base = OpSequence + Opcode(k)*SeqStride
		}
		seq.sequenceCodes = sequenceAt(base)
		for op := base; op < base+seqCount; op++ {
			sequenceByOpcode[op] = seq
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

func integerString(n int) string {
	if n > utf8.MaxRune || n < 0 {
		return string(utf8.RuneError)
	}
	return string(rune(n))
}

type integral interface {
	int | int8 | int16 | int32 | int64 | uint | uint8 | uint16 | uint32 | uint64 | uintptr
}

func integralSequence[T integral](elem Kind, base Opcode) SequenceOps {
	return sequence(elem, base, func(s Slot) T { return T(s.I) }, func(s *Slot, v T) { s.I = int(v) })
}

func complexSequence[T complex64 | complex128](elem Kind) SequenceOps {
	return sequence(elem, 0, func(s Slot) T { return T(readComplex(&s)) }, func(s *Slot, v T) { *s = ComplexSlot(complex128(v)) })
}

// Indirect slice instructions reserve a group for each kind.
const SeqStride Opcode = 8

// A group must fit all sequence operations.
const _ = SeqStride - seqCount

// Index only assigned operations. Indirect groups reserve gaps, while
// direct groups pack the same operations without a gap. All kinds sharing
// directAny have identical steps and use the same base.
var sequenceByOpcode [len(wireByExec)]*SequenceOps

func sequenceFor(op Opcode) *SequenceOps {
	if int(op) >= len(sequenceByOpcode) {
		return nil
	}
	return sequenceByOpcode[op]
}

func recordSequence(elem Kind) SequenceOps {
	ops := sequence(elem, 0, func(v Slot) Slot { return v }, func(d *Slot, v Slot) { *d = storage.Copy(v) })
	step := ops.step
	ops.step = func(r []Slot, in Instruction) {
		switch in.Op {
		case seqMake:
			d := &r[in.D]
			d.X = d.X.(*RecordShape).layout(elem).Make(r[in.A].I, r[in.B].I)
		case seqSet:
			a := sliceOf[Slot](r[in.D].X)
			storage.Store(&a[r[in.A].I], r[in.B])
		default:
			step(r, in)
		}
	}
	ops.array.borrow = storage.BorrowRecords
	ops.array.convert = storage.ConvertRecords
	return ops
}

func clearRecords(a []Slot, zero Slot) {
	for i := range a {
		storage.Store(&a[i], zero)
	}
}

func recordSliceCall(c *SequenceCall, elem Kind) func([]Slot) {
	d, x := c.Dst, c.Src
	switch c.Op {
	case "clear":
		zero := c.Shape.layout(elem).Zero
		return func(r []Slot) { clearRecords(sliceOf[Slot](r[x].X), zero) }
	case "copy":
		y := c.Args[0]
		return func(r []Slot) {
			a, b := sliceOf[Slot](r[x].X), sliceOf[Slot](r[y].X)
			r[d].I = storage.CopyRecords(a, b)
		}
	case "append":
		layout := c.Shape.layout(elem)
		return func(r []Slot) {
			var values []Slot
			if c.Spread {
				values = storage.Snapshot(sliceOf[Slot](r[c.Args[0]].X))
			} else {
				values = make([]Slot, len(c.Args))
				for i, arg := range c.Args {
					values[i] = storage.Copy(r[arg])
				}
			}
			r[d].X = layout.Append(sliceOf[Slot](r[x].X), values)
		}
	}
	panic("invalid record slice operation")
}
