package engine

import (
	"context"
	"errors"
	"go/token"
	"io"
	"math"
	"reflect"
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
	for _, op := range []Opcode{vm.Invalid, OpDirectHost, OpGuardCall, OpHostChain, OpClosureCall, OpMethodCall, OpMemoCall, OpMemoReturn, OpMemoWriteRef} {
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
	if count := len(names); count != wireCount || wireCount != 346 {
		t.Fatalf("image has %d assigned opcodes, want 346", count)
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

func TestImageMemoAvailability(t *testing.T) {
	if MemoEnabled {
		t.Skip("only applies to builds without memoization")
	}
	img := ProgramImage{Functions: []FunctionImage{{}}}
	p := newProgram(Code{Funcs: []*Function{{}}})
	if err := img.restoreMemo(p); err != nil {
		t.Fatal(err)
	}
	img.Functions[0].Memo = true
	if err := img.restoreMemo(p); err != ErrMemoDisabled {
		t.Fatalf("memoized image: %v", err)
	}
}

func TestImageAdapterMetadata(t *testing.T) {
	layout := methodLayout{Name: "pkg.(*Number).Add", Pointer: true, Receiver: Integer, Params: []Kind{Integer}, Result: Integer}
	body := &Function{FunctionCode: FunctionCode{Params: []Kind{PointerKind, Integer}, Results: []Kind{Integer}}}
	adapter := DirectMethod(func(MethodCall) Value { return Int(0) })
	hosts := Bindings{layout.Name: adapter}
	p := newProgram(Code{Funcs: []*Function{body}})
	desc := func(m methodLayout) *ImageDynamic {
		return &ImageDynamic{ID: 1, Kind: PointerKind, Methods: []imageMethod{{ID: "Add", Signature: 1, Function: 1, Adapter: &m}}}
	}
	if _, err := desc(layout).Restore(p, hosts); err != nil {
		t.Fatal(err)
	}
	for _, corrupt := range []func(*methodLayout){
		func(m *methodLayout) { m.Name = "pkg..Add" },
		func(m *methodLayout) { m.Name = "pkg.Number.Add" },
		func(m *methodLayout) { m.Name = "pkg.(*Number).Sub" },
		func(m *methodLayout) { m.Pointer = false },
		func(m *methodLayout) { m.Receiver = PointerKind },
		func(m *methodLayout) { m.Fields = []Kind{Integer} },
		func(m *methodLayout) { m.Result = Callable },
		func(m *methodLayout) { m.Result = Void },
		func(m *methodLayout) { m.Params = nil },
		func(m *methodLayout) { m.Params = []Kind{recordSlice} },
		func(m *methodLayout) { m.Params = []Kind{Text} },
	} {
		bad := layout
		corrupt(&bad)
		if _, err := desc(bad).Restore(p, Bindings{bad.Name: adapter}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestImagePromotedMethodPair(t *testing.T) {
	body := Function{Name: "<Read>", FunctionCode: FunctionCode{MethodWrap: true, Params: []Kind{PointerKind}, Results: []Kind{Integer}}}
	adapter := body
	other := body
	other.Params = []Kind{Structure}
	p := newProgram(Code{Funcs: []*Function{&body, &adapter, &other}})
	base := imageMethod{ID: "Read", Signature: 1, Function: 1}
	call := imageMethod{ID: "Read", Signature: 1, Function: 2, Direct: true}
	bad := call
	bad.Function = 3
	desc := ImageDynamic{ID: 1, Kind: PointerKind, Methods: []imageMethod{base, call}}
	if _, err := desc.Restore(p, nil); err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]imageMethod{{call}, {base, bad}, {base, call, call}, {base, call, base}} {
		desc.Methods = items
		if _, err := desc.Restore(p, nil); err == nil {
			t.Fatal("accepted inconsistent promoted method pair")
		}
	}
}

func TestImageDirectValidation(t *testing.T) {
	f := &Function{FunctionCode: FunctionCode{Size: 3, Params: []Kind{PointerKind}, Results: []Kind{Integer}, Code: []Instruction{{Op: OpDirectCall, D: 1, A: 2}}}}
	layout := functionLayout{
		Origin: HostOrigin{Name: "Read", External: true},
		Params: []DirectParam{{Kind: Structure, Fields: []Kind{Integer}, Pointer: true}},
		Result: DirectParam{Kind: Integer},
	}
	if !layout.valid(f, 2) || layout.valid(f, 1) {
		t.Fatal("invalid direct wrapper register")
	}
	for _, arg := range []DirectParam{
		{Kind: Structure, Fields: []Kind{Integer}},
		{Kind: Structure, Fields: []Kind{ReferenceSlice}, Pointer: true},
		{Kind: Integer, Pointer: true},
		{Kind: PointerKind},
		{Kind: Void},
	} {
		layout.Params[0] = arg
		if layout.valid(f, 2) {
			t.Fatalf("accepted %+v", arg)
		}
	}
}

func TestImageLibraryValidation(t *testing.T) {
	timer := HostOrigin{Name: "time.timer", Private: true, Signature: libraryAdapters["time"]["timer"].Signature}
	s := HostCallPlan{HostCall: HostCall{Origin: timer, X: 1}}
	if _, err := s.Link(nil); err != nil {
		t.Fatal(err)
	}
	if !s.Valid(3, 1) || s.Valid(2, 1) {
		t.Fatal("wrong timer result window")
	}
	s.X = 3
	if s.Valid(3, 1) {
		t.Fatal("invalid timer argument accepted")
	}
	now := HostOrigin{Name: "time.now", Private: true, Signature: libraryAdapters["time"]["now"].Signature}
	for _, mutate := range []func(*HostCallPlan){
		func(c *HostCallPlan) { c.Origin.Name = "time.unknown" },
		func(c *HostCallPlan) { c.Origin.Linked = true },
		func(c *HostCallPlan) { c.Origin.External = true },
		func(c *HostCallPlan) { c.Origin.Signature = "func()" },
		func(c *HostCallPlan) { c.X = 1 },
		func(c *HostCallPlan) { c.Boxed = &BoxedCallPlan{} },
	} {
		bad := HostCallPlan{HostCall: HostCall{Origin: now}}
		mutate(&bad)
		if _, err := bad.Link(Bindings{bad.Origin.Name: func() {}}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	var v int
	if _, err := timer.address(Bindings{"time.timer": &v}); err == nil {
		t.Fatal("private adapter used as address")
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

func TestImageErrorIdentity(t *testing.T) {
	for _, e := range []error{io.EOF, context.Canceled, context.DeadlineExceeded} {
		name, err := imageErrorName(e)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := imageErrorTarget(name); err != nil || got != e {
			t.Fatal(name, got, err)
		}
	}
	if _, err := imageErrorName(errors.New("EOF")); err == nil {
		t.Fatal("unregistered error")
	}
	if _, err := imageErrorTarget("io.Reader"); err == nil {
		t.Fatal("invalid library error")
	}
}

func TestImageQueryProvenance(t *testing.T) {
	// A copy holds the same function value but has lost registry provenance.
	for name, q := range NativeQueries() {
		copied := *q.Run.run
		if _, err := QueryName(NativeQuery{&copied}); err == nil {
			t.Errorf("unregistered query for %s", name)
		}
	}
}

func TestImageInvalidStream(t *testing.T) {
	p := new(Program)
	f := &Function{Module: p, Name: "<native.Read>", FunctionCode: FunctionCode{Params: []Kind{InterfaceKind, ByteSlice}, Results: []Kind{Integer, ErrorKind}}}
	for _, args := range [][]bytecode.StreamArg{
		{{Arg: 1, Method: "Missing"}}, {{Arg: 0, Method: "Read"}}, {{Arg: 3, Method: "Read"}}, {{Arg: 2, Method: "Read"}}, {{Arg: 1, Method: "Read"}, {Arg: 1, Method: "Write"}},
	} {
		v := FunctionImage{Streams: args}
		if v.RestoreInputs(f) == nil {
			t.Fatal(args)
		}
	}
	for _, name := range []string{"io.Reader.Write", "io.Writer.Write", "io.Reader.ReadByte"} {
		if run, _ := f.QueryTarget(name); run.Valid() {
			t.Fatal(name)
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

func TestImageBoxedWindows(t *testing.T) {
	c := &BoxedCallPlan{Args: []Variable{{Index: 1, Kind: Text}}, Fixed: 1, Spread: true, Tail: 2}
	printf := HostOrigin{Name: "fmt.Printf", Signature: "func(string, ...any) (int, error)"}
	s := HostCallPlan{HostCall: HostCall{Origin: printf, Boxed: c}}
	if _, err := s.Link(nil); err != nil {
		t.Fatal(err)
	}
	if !s.Valid(3, 1) || s.Valid(3, 2) || s.Valid(2, 0) {
		t.Fatal("unexpected result or tail window")
	}
	c.Args[0].Index = 3
	if s.Valid(3, 0) {
		t.Fatal("out-of-range argument")
	}
	c.Fixed = 0
	if _, err := s.Link(nil); err == nil {
		t.Fatal("accepted incorrect fixed arity")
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

func TestImageVariadicElementIdentity(t *testing.T) {
	intPtr := reflect.TypeFor[*int]()
	tail := &DynamicType{Kind: ReferenceSlice, ReflectInfo: &ReflectInfo{View: SliceViewOf(intPtr)}}
	elem := &DynamicType{Kind: PointerKind, ReflectInfo: &ReflectInfo{View: intPtr}}
	if !tail.variadicSliceOf(elem) {
		t.Fatal("valid pointer tail rejected")
	}
	elem.View = reflect.TypeFor[*string]()
	if tail.variadicSliceOf(elem) {
		t.Fatal("accepted unrelated pointer")
	}
	elem.Kind, elem.View = Integer, intPtr
	if tail.variadicSliceOf(elem) {
		t.Fatal("accepted wrong storage")
	}
}

func TestImageRejectsInvalidViewCycles(t *testing.T) {
	for _, view := range []ImageView{
		{Kind: reflect.Struct, Fields: []imageField{{Type: 0}}},
		{Kind: reflect.Pointer, Indirect: true, Element: 1},
		{Kind: reflect.Slice, Native: true, Element: 1},
	} {
		s := imageSymbols{ReflectionOnly: true, Views: []ImageView{view}}
		if _, err := s.restore(&Program{}, nil, nil); err == nil {
			t.Errorf("accepted invalid %s cycle", view.Kind)
		}
	}
}

func TestImageViewRestoreHelpers(t *testing.T) {
	views := []Type{reflect.TypeFor[int]()}
	view := ImageView{Element: 1, Kind: reflect.Pointer, Indirect: true}
	elem, err := view.element(views)
	if err != nil || elem != views[0] {
		t.Fatalf("element = %v, %v", elem, err)
	}
	if _, err := (ImageView{Element: 2}).element(views); err == nil {
		t.Fatal("invalid element accepted")
	}
	if err := (ImageView{Kind: reflect.Chan, Native: false, ChanDir: reflect.BothDir}).validateMetadata(); err == nil {
		t.Fatal("unexpected channel metadata accepted")
	}
}

// A nested field may lack its own storage descriptor.
func TestImageChannelField(t *testing.T) {
	for _, tc := range []struct {
		dir     reflect.ChanDir
		display string
		want    reflect.Type
	}{
		{reflect.SendDir, "<-chan int", reflect.TypeFor[chan<- int]()},
		{reflect.RecvDir, "", reflect.TypeFor[<-chan int]()},
		{reflect.BothDir, "", reflect.TypeFor[chan int]()},
		{0, "<-chan int", nil},
		{4, "chan int", nil},
	} {
		field := ImageView{Kind: reflect.Chan, Native: true, Element: 1, Display: tc.display, ChanDir: tc.dir}
		s := imageSymbols{ReflectionOnly: true, Views: []ImageView{{Native: true, Kind: reflect.Int}, field}}
		views, err := s.restore(&Program{}, nil, nil)
		if (err != nil) != (tc.want == nil) || err == nil && views[1] != tc.want {
			t.Errorf("direction %v, display %q: got %v, %v, want %v", tc.dir, tc.display, views, err, tc.want)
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
