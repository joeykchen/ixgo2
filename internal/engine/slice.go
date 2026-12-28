package engine

import (
	"math"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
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

func (c *SequenceCall) firstArg() Reg { return c.Args[0] }

func (c *SequenceCall) bind() func([]Slot) {
	d, x := c.Dst, c.Src
	if c.Kind == Text {
		return func(r []Slot) { r[d].PutText(r[x].Text()[r[c.Lo].I:r[c.Hi].I]) }
	}
	switch c.Op {
	case "copyString":
		y := c.firstArg()
		return func(r []Slot) { r[d].PutInt(copy(sliceOf[byte](r[x].X), r[y].Text())) }
	case "appendString":
		y := c.firstArg()
		return func(r []Slot) {
			a, s := sliceOf[byte](r[x].X), r[y].Text()
			checkGrowth(ByteKind, len(a), len(s))
			r[d] = Slot{X: append(a, s...)}
		}
	}
	seq := c.Kind.Sequence()
	plan := sequencePlan{d: d, x: x}
	switch c.Op {
	case "address":
		plan.op, plan.y = seqAddress, c.Lo
	case "slice":
		plan.op, plan.y, plan.hi = seqSlice, c.Lo, c.Hi
		if c.Full {
			plan.op, plan.limit = seqSlice3, c.Limit
		}
	default:
		if c.Kind.RecordSequence() {
			return recordSliceCall(c, seq.Elem)
		}
		switch c.Op {
		case "clear":
			plan.op = seqClear
		case "copy":
			plan.op, plan.y = seqCopy, c.firstArg()
		case "append":
			if c.Spread {
				plan.op, plan.y = seqSpread, c.firstArg()
			} else {
				plan.op, plan.args = seqExtend, c.Args
			}
		default:
			panic("invalid slice operation")
		}
	}
	return seq.bind(plan)
}

func (c *SequenceCall) argsAre(n int) bool { return len(c.Args) == n }

func (c *SequenceCall) validOperation() bool {
	switch c.Op {
	case "copyString", "appendString":
		return c.Kind == ByteSlice && c.argsAre(1)
	case "clear":
		return c.argsAre(0)
	case "copy":
		return c.argsAre(1)
	case "append":
		return !c.Spread || c.argsAre(1)
	}
	return false
}

func (c *SequenceCall) validOperands(n int) bool {
	return validRegisterSet(n, c.Dst, c.Src) && validRegisterSet(n, c.Args...)
}

func (c *SequenceCall) valid(n int) bool {
	if !c.validOperands(n) || (!c.Kind.IsSlice() && c.Kind != Text) {
		return false
	}
	if c.Op == "slice" {
		return validRegisterSet(n, c.Lo, c.Hi) && (!c.Full || validRegisterSet(n, c.Limit) && c.Kind != Text)
	}
	if c.Op == "address" {
		return validRegisterSet(n, c.Lo) && c.Kind.IsSlice()
	}
	if c.Kind == Text || c.Kind.RecordSequence() && (c.Shape == nil || c.Kind == ArraySlice && !c.Shape.Zero.HoldsArray()) {
		return false
	}
	return c.validOperation()
}

func SliceLimit(bytes bool) int {
	if bytes {
		return maxByteLength
	}
	return MaxElements
}

func sliceLimit(elem Kind) int {
	return SliceLimit(elem == ByteKind)
}

// Go's gc runtime uses at most 48 heap address bits. Distinguish requests
// that cannot fit even there from otherwise valid sizes beyond the VM quota.
// Only the failure path needs the width of a nonempty element.
func maxMakeLen(elem reflect.Type) uint64 {
	const maxBytes = min(uint64(1)<<48, uint64(^uintptr(0)))
	return maxBytes / uint64(elem.Size())
}

func checkMakeSlice(n, capacity int, elem Kind) {
	if elem == EmptyRecord || elem == ByteKind && capacity <= maxByteLength {
		return
	}
	limit := maxMakeLen(elem.ArrayOps().elem)
	if n < 0 || uint64(n) > limit {
		panic(storage.BoundsError("makeslice: len out of range"))
	}
	if n > capacity || uint64(capacity) > limit {
		panic(storage.BoundsError("makeslice: cap out of range"))
	}
	panic("slice capacity exceeds limit")
}

func checkGrowth(elem Kind, n, extra int) {
	if extra <= sliceLimit(elem)-n {
		return
	}
	// Empty elements consume no backing storage, but the length must fit int.
	if elem != EmptyRecord {
		panic("slice length exceeds limit")
	}
	if extra > math.MaxInt-n {
		panic(storage.BoundsError("len out of range"))
	}
}

// Resolve names once. A single typed routine handles the builtins
// that carry more operands than a sequence instruction.
type sequencePlan struct {
	op                 sequenceOp
	d, x, y, hi, limit Reg
	args               []Reg
}

type sequenceOp uint8

const (
	seqClear sequenceOp = iota
	seqCopy
	seqSpread
	seqExtend
	seqSlice
	seqSlice3
	seqAddress
)

// The element representation is fixed at compile time, including for nil
// slices, where there is no backing array to discover it from.
type SequenceOps struct {
	sequenceCodes
	Elem   Kind
	zero   any
	bind   func(sequencePlan) func([]Slot)
	assign func(any, int, Slot)
	array  *arrayOps
	step   func([]Slot, Instruction)
}

// All typed slices share the element-address operation. Strings remain read-only.
var sequences = [...]SequenceOps{
	Text:           {sequenceCodes: sequenceCodes{Length: opLenS, Get: opStringByte}},
	Integers:       integralSequence[int](Integer, directI),
	floats:         sequence(Floating, directF, func(s Slot) float64 { return s.Float() }, func(s *Slot, v float64) { s.PutFloat(v) }),
	ByteSlice:      integralSequence[byte](ByteKind, directByte),
	RuneSlice:      integralSequence[rune](RuneKind, directRune),
	stringSlice:    sequence(Text, directString, func(s Slot) string { return s.Text() }, func(s *Slot, v string) { s.PutText(v) }),
	boolSlice:      sequence(Boolean, directBool, func(s Slot) bool { return s.Bool() }, func(s *Slot, v bool) { s.PutBool(v) }),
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
	float32Slice:   sequence(Float32Kind, 0, func(s Slot) float32 { return float32(s.Float()) }, func(s *Slot, v float32) { s.PutFloat(float64(v)) }),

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
	return sequence(elem, directAny, func(s Slot) any { return s.X }, func(s *Slot, v any) { *s = Slot{X: v} })
}

func sequence[T comparable](elem Kind, base Opcode, read func(Slot) T, write func(*Slot, T)) SequenceOps {
	ops := SequenceOps{
		sequenceCodes: sequenceCodes{Length: base},
		Elem:          elem, zero: []T(nil), array: arrayOf[T](),
		assign: func(a any, i int, s Slot) { a.([]T)[i] = read(s) },
	}
	ops.bind = func(p sequencePlan) func([]Slot) {
		return func(r []Slot) {
			src := r[p.x].X
			a, ok := src.([]T)
			switch p.op {
			case seqClear:
				clear(a)
			case seqCopy:
				r[p.d].PutInt(copy(a, sliceOf[T](r[p.y].X)))
			case seqSpread:
				b := sliceOf[T](r[p.y].X)
				checkGrowth(elem, len(a), len(b))
				r[p.d] = Slot{X: append(a, b...)}
			case seqExtend:
				n := len(a)
				checkGrowth(elem, n, len(p.args))
				a = slices.Grow(a, len(p.args))[:n+len(p.args)]
				for i, arg := range p.args {
					a[n+i] = read(r[arg])
				}
				r[p.d] = Slot{X: a}
			case seqSlice:
				lo, hi := r[p.y].I, r[p.hi].I
				if ok && lo == 0 && hi == len(a) {
					r[p.d] = Slot{X: src}
				} else {
					r[p.d] = Slot{X: a[lo:hi]}
				}
			case seqSlice3:
				r[p.d] = Slot{X: a[r[p.y].I:r[p.hi].I:r[p.limit].I]}
			case seqAddress:
				r[p.d] = Slot{X: &a[r[p.y].I]}
			}
		}
	}
	ops.step = func(r []Slot, in Instruction) {
		d, x := &r[in.D], &r[in.A]
		switch in.Op {
		case seqSet:
			dst := sliceOf[T](d.X)
			dst[x.I] = read(r[in.B])
			return
		case seqMake:
			n, capacity := x.I, r[in.B].I
			if capacity > MaxElements {
				checkMakeSlice(n, capacity, elem)
			}
			*d = Slot{X: make([]T, n, capacity)}
			return
		}
		a := sliceOf[T](x.X)
		switch in.Op {
		case seqLen:
			d.PutInt(len(a))
		case seqCap:
			d.PutInt(cap(a))
		case seqGet:
			write(d, a[r[in.B].I])
		case seqNil:
			d.PutBool(a == nil)
		case seqAppend:
			checkGrowth(elem, len(a), 1)
			*d = Slot{X: append(a, read(r[in.B]))}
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

func (k Kind) slotSequence() bool { return k.slotSlice() || k.SlotArray() }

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

// Arrays and slices share backing storage, including private []Slot data
// that must never be exposed as a native type.
func (k Kind) backingSliceType() reflect.Type { return reflect.TypeOf(k.Sequence().zero) }

// A zero slot still denotes a nil slice of the declared backing type.
func (k Kind) sliceData(x any) any {
	if x == nil {
		return k.Sequence().zero
	}
	return x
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
	return sequence(elem, base, func(s Slot) T { return T(s.I) }, func(s *Slot, v T) { s.PutInt(int(v)) })
}

func complexSequence[T complex64 | complex128](elem Kind) SequenceOps {
	return sequence(elem, 0, func(s Slot) T { return T(s.Complex()) }, func(s *Slot, v T) { *s = vm.Complex(complex128(v)) })
}

// IXG10 reserves a group per slice kind, independent of runtime-only opcodes.
const (
	OpSequence Opcode = 258
	SeqStride  Opcode = 8
	_                 = SeqStride - seqCount // All sequence operations must fit in a group.
)

// Index only assigned operations. Indirect groups reserve gaps, while
// direct groups pack the same operations without a gap. All kinds sharing
// directAny have identical steps and use the same base.
var sequenceByOpcode [len(opcodeNames)]*SequenceOps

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
			*d = Slot{X: d.X.(*RecordShape).layout(elem).Make(r[in.A].I, r[in.B].I)}
		case seqSet:
			a := sliceOf[Slot](r[in.D].X)
			storage.Store(&a[r[in.A].I], r[in.B])
		default:
			step(r, in)
		}
	}
	ops.array.borrow = storage.BorrowRecords
	return ops
}

func recordSliceCall(c *SequenceCall, elem Kind) func([]Slot) {
	d, x := c.Dst, c.Src
	switch c.Op {
	case "clear":
		layout := c.Shape.layout(elem)
		return func(r []Slot) { layout.Clear(sliceOf[Slot](r[x].X)) }
	case "copy":
		y := c.firstArg()
		return func(r []Slot) {
			a, b := sliceOf[Slot](r[x].X), sliceOf[Slot](r[y].X)
			r[d].PutInt(storage.CopyRecords(a, b))
		}
	case "append":
		layout := c.Shape.layout(elem)
		if c.Spread {
			y := c.firstArg()
			return func(r []Slot) {
				r[d] = Slot{X: layout.AppendSlice(sliceOf[Slot](r[x].X), sliceOf[Slot](r[y].X))}
			}
		}
		args := c.Args
		return func(r []Slot) {
			values := make([]Slot, len(args))
			for i, arg := range args {
				values[i] = storage.Copy(r[arg])
			}
			r[d] = Slot{X: layout.Append(sliceOf[Slot](r[x].X), values)}
		}
	}
	panic("invalid record slice operation")
}
