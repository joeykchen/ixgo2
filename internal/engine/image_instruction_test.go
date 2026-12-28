package engine

import (
	"go/token"
	"math"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestImageInstructionLimit(t *testing.T) {
	for _, n := range []int{65535, 65536} {
		p := newProgram(Code{Funcs: make([]*Function, 1)})
		img := ProgramImage{Functions: []FunctionImage{{Size: 1, Code: make([]Instruction, n), Locations: make([]token.Pos, n)}}}
		for j := range img.Functions[0].Code {
			img.Functions[0].Code[j].Op = vm.Move
		}
		if err := img.initFunctions(p); (err == nil) != (n == 65535) {
			t.Fatalf("instruction count %d: %v", n, err)
		}
	}
}

func TestImageOpcodeCoverage(t *testing.T) {
	// An IXG10 image must still read cap(s) when a runtime-only opcode is added.
	if got := Uint16Slice.Sequence().Capacity; got != 555 {
		t.Fatalf("CapUint16Slice = %d, want IXG10 opcode 555", got)
	}
	names := map[string]Opcode{}
	for i := 0; i <= math.MaxUint16; i++ {
		op := Opcode(i)
		name := OpcodeName(op)
		if ValidImageOpcode(op) != (name != "") {
			t.Fatalf("opcode %d: inconsistent image support for %q", op, name)
		}
		if name == "" {
			continue
		}
		if prev, ok := names[name]; ok {
			t.Fatalf("opcodes %d and %d share %q", prev, op, name)
		}
		names[name] = op
	}
	if len(names) != 347 {
		t.Fatalf("got %d portable opcodes", len(names))
	}
	for _, op := range []Opcode{vm.Invalid, OpHostChain, OpHostMethod, OpMemoReturn, OpDirectHost, opMapEnd, opInstanceHost, ^Opcode(0)} {
		if ValidImageOpcode(op) {
			t.Errorf("accepted process-local opcode %d", op)
		}
	}
}

func TestSliceOpcodeBounds(t *testing.T) {
	f := &Function{Module: new(Program)}
	f.Size = 1
	for _, op := range []Opcode{OpSequence + Opcode(Integers)*SeqStride, seqBaseInt8Slice + seqCount, ^Opcode(0)} {
		if f.ValidImageInstruction(0, Instruction{Op: op}) {
			t.Errorf("accepted unassigned slice opcode %d", op)
		}
	}

	// Direct unary operations can leave B outside the frame.
	for _, op := range []Opcode{opCapI, opNilBool, opLenRune} {
		in := Instruction{Op: op, B: ^Reg(0)}
		if !f.ValidImageInstruction(0, in) {
			t.Fatalf("opcode %d requires an unused register", op)
		}
		seq := sequenceFor(op)
		in.Op -= seq.Length
		seq.step(make([]Slot, 1), in)
	}
}

// D may be a source, a partial write, or the start of a two-slot result.
// The optimizer and image linker must agree even when B is an immediate.
func TestExtensionRegisters(t *testing.T) {
	f := &Function{Module: new(Program)}
	for _, tc := range []struct {
		op     Opcode
		reads  []Reg
		writes vm.Writes
	}{
		{OpGetField, []Reg{1}, vm.Writes{First: 2, Full: 1}},
		{OpArrayView, []Reg{1}, vm.Writes{First: 2, Full: 1}},
		{opAppendByte, []Reg{1, 0}, vm.Writes{First: 2, Partial: 1}},
		{seqBaseUint16Slice + seqGet, []Reg{1, 0}, vm.Writes{First: 2, Partial: 1}},
		{seqBaseFloat32Slice + seqGet, []Reg{1, 0}, vm.Writes{First: 2, Partial: 1}},
		{seqBaseComplex128Slice + seqGet, []Reg{1, 0}, vm.Writes{First: 2, Full: 1}},
		{seqBaseRecordSlice + seqGet, []Reg{1, 0}, vm.Writes{First: 2, Full: 1}},
		{seqBaseReferenceSlice + seqGet, []Reg{1, 0}, vm.Writes{First: 2, Full: 1}},
		{OpMapGetOK, []Reg{1, 0}, vm.Writes{First: 2, Full: 1, Partial: 1}},
		{OpWriteRef, []Reg{2, 0}, vm.Writes{}},
		{opSetString, []Reg{2, 1, 0}, vm.Writes{}},
		{OpPanic, []Reg{2}, vm.Writes{}},
	} {
		in := Instruction{Op: tc.op, D: 2, A: 1, B: 0}
		var reads []Reg
		w, ok := f.registerEffects(in, func(r Reg) { reads = append(reads, r) })
		if !ok || !slices.Equal(reads, tc.reads) || w != tc.writes {
			t.Fatalf("opcode %d reads %v, writes %+v", tc.op, reads, w)
		}
		f.Size = 2 + max(1, w.Full+w.Partial)
		if !f.ValidImageInstruction(0, in) {
			t.Fatalf("opcode %d rejected an exact fit", tc.op)
		}
		in.D++
		if f.ValidImageInstruction(0, in) {
			t.Fatalf("opcode %d accepted a short frame", tc.op)
		}
		in.D--
		for _, r := range []*Reg{&in.A, &in.B} {
			old := *r
			*r = Reg(f.Size)
			want := !slices.Contains(tc.reads, old)
			if f.ValidImageInstruction(0, in) != want {
				t.Fatalf("opcode %d incorrect bound for source %d", tc.op, old)
			}
			*r = old
		}
	}
}

// Pin wire order independently of both the execution enum and imagegen.
func TestDirectSliceOpcodes(t *testing.T) {
	kinds := []struct {
		k      Kind
		suffix string
	}{
		{Integers, "I"}, {floats, "F"}, {ByteSlice, "Byte"}, {RuneSlice, "Rune"}, {boolSlice, "Bool"}, {stringSlice, "String"}, {AnySlice, "Any"},
	}
	verbs := []struct {
		name    string
		reads   registerMask
		partial int
	}{
		{"Len", readA, 1}, {"Cap", readA, 1}, {"Make", readA | readB, 1}, {"Get", readA | readB, 1},
		{"Set", readD | readA | readB, 0}, {"Nil", readA, 1}, {"Append", readA | readB, 1},
	}
	for i, kind := range kinds {
		seq := kind.k.Sequence()
		codes := [...]Opcode{seq.Length, seq.Capacity, seq.Make, seq.Get, seq.Set, seq.NilTest, seq.Append}
		for j, verb := range verbs {
			op := directSliceBase + Opcode(i)*seqCount + Opcode(j)
			if op != codes[j] || OpcodeName(op) != verb.name+kind.suffix {
				t.Fatalf("opcode %d: got %s, want %s%s", op, OpcodeName(op), verb.name, kind.suffix)
			}
			if reads, full, partial := fixedOperands(op); reads != verb.reads || full != 0 || partial != verb.partial {
				t.Errorf("%s: operands %d %d %d", OpcodeName(op), reads, full, partial)
			}
		}
	}
	if SeqStride != 8 {
		t.Fatal("indirect slice stride changed")
	}
}

func TestImagePrintValidation(t *testing.T) {
	for _, p := range []PrintPlan{
		{},
		{Op: 255},
		{Op: RenderWords, Src: 2},
		{Op: RenderString, Dst: 2},
		{Op: RenderNil, Src: 1},
		{Op: RenderPointer, Fields: []Kind{Integer}},
		{Op: RenderAddress, Fields: []Kind{Integer}},
		{Op: RenderRecord, Fields: []Kind{Structure}},
		{Op: RenderRecordPointer, Fields: slices.Repeat([]Kind{Integer}, math.MaxUint16)},
	} {
		if _, err := (ImageOperation{Print: &p}).Restore(2); err == nil {
			t.Errorf("accepted op %d with %d field(s)", p.Op, len(p.Fields))
		}
	}
}

func TestImageBoundsValidation(t *testing.T) {
	for _, c := range []BoundsCheck{
		{Op: 255},
		{Op: CheckIndex, Lo: 4},
		{Op: CheckIndex, Size: 4},
		{Op: CheckSlice, Kind: Integers, Hi: 4},
		{Op: CheckSlice, Kind: Text, Full: true},
		{Op: CheckSlice, Kind: Integers, Limit: 4, Full: true},
		{Op: CheckSlice, Kind: Integer},
		{Op: CheckLocalArray, Kind: Integers},
		{Op: CheckPrefix, Kind: ArrayOf(Integer, 3), Limit: 4},
	} {
		if _, err := (ImageOperation{Bounds: &c}).Restore(4); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	if _, err := (ImageOperation{Bounds: &BoundsCheck{Op: CheckIndex}, Sequence: &SequenceCall{Kind: Text, Op: "slice"}}).Restore(4); err == nil {
		t.Fatal("ambiguous operation")
	}
}

func TestImageViewValidation(t *testing.T) {
	for _, c := range []ViewPlan{
		{Op: "unknown"},
		{Op: "cell", Kind: Floating},
		{Op: "cell", Kind: ByteKind, Dst: 4},
		{Op: "Slice", Kind: Integer, Arg: 4},
		{Op: "Slice", Kind: Integer, Owned: true},
		{Op: "String", Kind: Integer},
		{Op: "StringData", Src: 4, Element: 1},
		{Op: "StringData", Indexed: true, Element: 1},
		{Op: "SliceData", Kind: ByteSlice},
		{Op: "SliceData", Kind: ByteSlice, Element: 1, Indexed: true},
		{Op: "SliceData", Kind: Integers, Element: 1, Literal: true},
	} {
		if _, err := (ImageOperation{View: &c}).Restore(4); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}
