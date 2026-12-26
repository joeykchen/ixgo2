package engine

import (
	"go/token"
	"math"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestImageInstructionLimit(t *testing.T) {
	for _, n := range []int{65535, 65536} {
		p := newProgram(Code{Funcs: make([]*Function, 1)})
		img := ProgramImage{Functions: []FunctionImage{{Size: 1, Code: make([]bytecode.Instruction, n), Locations: make([]token.Pos, n)}}}
		if err := img.initFunctions(p); (err == nil) != (n == 65535) {
			t.Fatalf("instruction count %d: %v", n, err)
		}
	}
}

func TestImageOpcodeNumbers(t *testing.T) {
	// Fix representative wire IDs independently of the execution enum.
	for _, tc := range []struct {
		wire bytecode.WireOpcode
		op   Opcode
		name string
	}{
		{0, vm.Move, "Move"},
		{69, vm.Host, "Host"},
		{77, vm.Store, "Store"},
		{78, vm.IAddImm, "IAddImm"},
		{83, vm.NextImm, "NextImm"},
		{84, OpCall, "Call"},
		{94, OpGoexit, "Goexit"},
		{175, OpClosure, "Closure"},
		{213, OpChanSend, "ChanSend"},
		{215, OpChanRecvOK, "ChanRecvOK"},
		{237, OpBuiltin, "Builtin"},
		{238, OpSequence + Opcode(int8Slice)*SeqStride + seqLen, "LenInt8Slice"},
		{269, OpSequence + Opcode(Uint16Slice)*SeqStride + seqGet, "GetUint16Slice"},
		{342, OpSequence + Opcode(ArraySlice)*SeqStride + seqAppend, "AppendArraySlice"},
		{343, OpGosched, "Gosched"},
		{344, OpNumGoroutine, "NumGoroutine"},
		{345, OpAcquire, "Acquire"},
		{346, OpStack, "Stack"},
	} {
		if op, name := DescribeOpcode(tc.wire); op != tc.op || name != tc.name {
			t.Errorf("wire %d: got %d, %q, want %d, %q", tc.wire, op, name, tc.op, tc.name)
		}
	}
	for _, wire := range []bytecode.WireOpcode{bytecode.WireOpcode(wireCount), 0xffff} {
		if _, err := LinkInstruction(bytecode.Instruction{Op: wire}); err == nil {
			t.Errorf("accepted unassigned wire opcode %d", wire)
		}
		if op, name := DescribeOpcode(wire); op != vm.Invalid || name != "" {
			t.Errorf("unassigned wire %d: got %d, %q", wire, op, name)
		}
	}
	for _, op := range []Opcode{vm.Invalid, OpDirectHost, OpGuardCall, OpHostChain, OpClosureCall, OpMethodCall, OpMemoCall, OpMemoReturn, OpMemoWriteRef, opMapChunk, opMapEnd} {
		if _, err := saveInstruction(Instruction{Op: op}); err == nil {
			t.Errorf("unexpected image mapping for execution opcode %d", op)
		}
	}
}

func TestImageOpcodeCoverage(t *testing.T) {
	// Check both tables without assuming dense or ordered execution codes.
	names := make(map[string]int)
	for id, op := range execByWire {
		got, name := DescribeOpcode(bytecode.WireOpcode(id))
		if op == vm.Invalid || got != op || name == "" {
			t.Fatalf("wire %d: got %d, %q, want opcode %d and a name", id, got, name, op)
		}
		if prev, ok := names[name]; ok {
			t.Errorf("wire %d and %d share mnemonic %q", prev, id, name)
		}
		names[name] = id
		in := Instruction{Op: op, D: 3, A: 4, B: 5}
		wire, err := saveInstruction(in)
		if err != nil || int(wire.Op) != id {
			t.Fatalf("opcode %d: got %v, %v, want wire %d", op, wire, err, id)
		}
		if got, err := LinkInstruction(wire); err != nil || got != in {
			t.Fatalf("wire %d: %v, %v", id, got, err)
		}
	}
	if count := len(names); count != wireCount || wireCount != 347 {
		t.Fatalf("image has %d assigned opcodes, want 347", count)
	}

	for k, seq := range sequences {
		if seq.step == nil {
			continue
		}
		for _, op := range []Opcode{seq.Length, seq.Capacity, seq.Make, seq.Get, seq.Set, seq.NilTest, seq.Append} {
			if _, err := saveInstruction(Instruction{Op: op}); err != nil {
				t.Errorf("kind %d: %v", k, err)
			}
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
		{opAppendByte, []Reg{1, 0}, vm.Writes{First: 2, Partial: 1}},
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
			wire := bytecode.WireOpcode(96 + 7*i + j)
			op, name := DescribeOpcode(wire)
			if op != codes[j] || name != verb.name+kind.suffix {
				t.Fatalf("wire %d: %d %s, want %d %s%s", wire, op, name, codes[j], verb.name, kind.suffix)
			}
			if reads, full, partial := fixedOperands(op); reads != verb.reads || full != 0 || partial != verb.partial {
				t.Errorf("%s: operands %d %d %d", name, reads, full, partial)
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
