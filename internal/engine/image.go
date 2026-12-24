package engine

import (
	"fmt"
	"go/token"
	"math"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/typetable"
	"github.com/joeykchen/ixgo2/internal/vm"
)

const imageBoxedFlag vm.Kind = 1 << 7

type ProgramImage struct {
	Exports             []imageExport
	Globals             int
	Aggregates          []ImageAggregate
	Variables           []bytecode.Variable[Kind]
	Embedded            []ImageEmbed
	Functions           bytecode.Table[FunctionImage]
	Names               []bytecode.Entry[Reg]
	CallbackIDs         []bytecode.Entry[int]
	Init                []Reg
	Finalizers, Tracing bool
	DebugTypes          typetable.Table
	Symbols             *imageSymbols
	ScopeDigests        []string
}

type FunctionImage struct {
	Calls                                        []HostCall
	Operations                                   []ImageOperation
	Name, Qualified                              string
	Entry                                        token.Pos
	Size                                         int
	BodyEnd, RangeCell                           Reg
	Params, Results                              []Kind
	Code                                         []bytecode.Instruction
	Locations                                    []token.Pos
	Literals                                     []ImageLiteral
	Captures                                     [][2]Reg
	Signatures                                   []int
	Pointers                                     []bytecode.PointerArg[Kind]
	Streams                                      []bytecode.StreamArg
	MemoReceiver                                 *imageMemoReceiver
	Refs                                         []DebugRef
	Memo, Atomic, Variadic, MethodWrap, HostWrap bool
}

type ImageLiteral struct {
	Index   Reg
	Kind    vm.Kind
	Bool    bool
	Int     int
	Float   uint64
	Text    string
	Closure int // one-based function index
	Bound   int
	Error   string
	Dynamic *ImageDynamic
	Method  *imageMethod
	Factory *ImageFactory
	Direct  *functionLayout
	Adapter *methodLayout
	Record  ImageRecord
	Select  *bytecode.Select
	Query   string
	Address *HostOrigin
	Reentry *ImageCallback
}

// Validate checks the same literal variant rules for linking and import
// inspection. Type assertions may pair a descriptor with scalar flags.
func (x *ImageLiteral) Validate() error {
	k, boxed := x.BoxedKind()
	if boxed && (!k.IsScalar() || k.IsComplex()) {
		return fmt.Errorf("ixgo2: invalid boxed literal")
	}
	refs := bytecode.Presence(boxed, x.Closure != 0, x.Bound != 0, x.Error != "",
		x.Dynamic != nil, x.Method != nil, x.Factory != nil, x.Direct != nil,
		x.Adapter != nil, x.Record != nil, x.Select != nil, x.Query != "",
		x.Address != nil, x.Reentry != nil)
	if refs&(refs-1) != 0 {
		return fmt.Errorf("ixgo2: ambiguous literal")
	}
	if x.Reentry != nil && (x.Kind != 0 || x.Bool || x.Int != 0 || x.Float != 0 || x.Text != "") {
		return fmt.Errorf("ixgo2: invalid callback literal")
	}
	return nil
}

// BoxedKind identifies a built-in scalar stored in an interface literal.
func (x *ImageLiteral) BoxedKind() (Kind, bool) {
	return Kind(x.Kind &^ imageBoxedFlag), x.Kind&imageBoxedFlag != 0
}

// Slot returns the scalar fields before any object references are linked.
func (x *ImageLiteral) Slot() Slot {
	return Slot{Kind: x.Kind, B: x.Bool, I: x.Int, F: math.Float64frombits(x.Float), Text: x.Text}
}

// LoadOptions configures the host side of a bytecode link. The zero value
// uses the supplied bindings and leaves scoped exits disabled.
type LoadOptions struct {
	// ExecutionTracker observes new instances in this process.
	ExecutionTracker *trace.ExecutionTracker
	// ScopedExits authorizes optimizations against the current bindings.
	ScopedExits []ScopedExit
	// ScalarType and StructType resolve named Go types used by the image.
	// These resolvers must match the package path, name and underlying kind.
	ScalarType, StructType func(path, name string, underlying reflect.Type) reflect.Type

	// Reusing compile options must still disable rules for patched packages.
	patches map[string]SourcePackage
}

func WithPatches(opt LoadOptions, patches map[string]SourcePackage) LoadOptions {
	opt.patches = patches
	return opt
}

// Give each function a private window into a batch allocation. Appends
// cannot overwrite the next function's records.
func takeWindow[T any](rest *[]T, n int) []T {
	window := (*rest)[:n:n]
	*rest = (*rest)[n:]
	return window
}

// Link resolves an in-memory image against the current bindings and builds
// the execution plans only after validating all function references.
func (img *ProgramImage) Link(fs *token.FileSet, header [bytecode.HeaderSize]byte, opt LoadOptions, bindings Bindings) (*Program, error) {
	if img.Globals < 0 || img.Globals > 1<<16 || len(img.Functions) > 1<<16 {
		return nil, fmt.Errorf("ixgo2: invalid program size")
	}
	p := newProgram(Code{
		ImageHeader:  header,
		Files:        fs,
		Tracing:      img.Tracing,
		Finalizers:   img.Finalizers,
		Tracker:      opt.ExecutionTracker,
		scopeDigests: img.ScopeDigests,
		GlobalCount:  img.Globals,
		Globals:      make(map[string]Variable, len(img.Variables)),
		Names:        make(map[string]Reg, len(img.Names)),
		Funcs:        make([]*Function, len(img.Functions)),
	})
	if len(img.CallbackIDs) != 0 {
		p.code.CallbackIDs = make(map[string]int, len(img.CallbackIDs))
		for _, item := range img.CallbackIDs {
			if item.Key == "" || item.Value <= 0 || p.code.CallbackIDs[item.Key] != 0 {
				return nil, fmt.Errorf("ixgo2: invalid callback signature")
			}
			p.code.CallbackIDs[item.Key] = item.Value
		}
	}
	for _, v := range img.Variables {
		if int(v.Index) >= p.code.GlobalCount {
			return nil, fmt.Errorf("ixgo2: invalid global %q", v.Name)
		}
		p.code.Globals[v.Name] = Variable{v.Index, v.Kind}
	}
	if err := img.restoreAggregates(p); err != nil {
		return nil, err
	}
	if err := img.restoreEmbedded(p); err != nil {
		return nil, err
	}
	for _, v := range img.Names {
		if int(v.Value) >= len(p.code.Funcs) {
			return nil, fmt.Errorf("ixgo2: invalid function %q", v.Key)
		}
		p.code.Names[v.Key] = v.Value
	}
	for _, id := range img.Init {
		if int(id) >= len(p.code.Funcs) || len(img.Functions[id].Params) != 0 {
			return nil, fmt.Errorf("ixgo2: invalid initializer")
		}
		p.code.Init = append(p.code.Init, Initializer{ID: id})
	}
	if err := img.initFunctions(p); err != nil {
		return nil, err
	}
	if img.Symbols != nil && !img.Symbols.ReflectionOnly {
		p.code.Symbols = &HostSymbols{Methods: map[*Function]string{}}
	}
	bound := map[int]*DynamicType{}
	bindings, scopes, err := ScopedBindings(opt, bindings, func(digest string) bool {
		return slices.Contains(img.ScopeDigests, digest)
	})
	if err != nil {
		return nil, err
	}
	if err := p.linkExports(img.Exports, opt, bound, bindings); err != nil {
		return nil, err
	}
	var views []Type
	if img.Symbols != nil {
		if views, err = img.Symbols.restore(p, bound, bindings); err != nil {
			return nil, err
		}
	}
	// Resolve function references only after allocating the full table.
	for j := range img.Functions {
		v := &img.Functions[j]
		if err := v.restore(p.code.Funcs[j], bound, bindings); err != nil {
			return nil, err
		}
	}
	if img.Symbols != nil {
		if err := img.Symbols.linkAdapters(p, bound, views); err != nil {
			return nil, err
		}
	}
	if err := p.validateImage(); err != nil {
		return nil, err
	}
	if err := img.restoreMemo(p); err != nil {
		return nil, err
	}
	planExecution(p, scopes)
	return p, nil
}

// Install all frames and call records before linking literals. A factory
// may reference a wrapper later in the image.
func (img *ProgramImage) initFunctions(p *Program) error {
	var instructions, calls, literals, operations, captures int
	for j := range img.Functions {
		f := &img.Functions[j]
		if f.Size < len(f.Params) || f.Size > 1<<16 || int(f.RangeCell) > f.Size ||
			len(f.Code) == 0 || len(f.Code) > 1<<16 || len(f.Code) != len(f.Locations) || int(f.BodyEnd) > len(f.Code) {
			return fmt.Errorf("ixgo2: invalid function %s", f.Name)
		}
		instructions += len(f.Code)
		calls += len(f.Calls)
		literals += len(f.Literals)
		operations += len(f.Operations)
		captures += len(f.Captures)
	}
	functions := make([]Function, len(img.Functions))
	code := make([]Instruction, instructions)
	plans := make([]HostCallPlan, calls)
	native := make([]NativeCall, calls)
	lits := make([]Literal, literals)
	ops := make([]operation, operations)
	cells := make([]Capture, captures)
	for j := range img.Functions {
		v := &img.Functions[j]
		f := &functions[j]
		p.code.Funcs[j] = f
		f.Module, f.ID, f.Name = p, Reg(j), v.Name
		f.FunctionDebug = FunctionDebug{Qualified: v.Qualified, Entry: v.Entry, Locations: v.Locations}
		f.FunctionCode = FunctionCode{
			Size: v.Size, BodyEnd: v.BodyEnd, RangeCell: v.RangeCell,
			Params: v.Params, Results: v.Results,
			Atomic: v.Atomic, Variadic: v.Variadic, MethodWrap: v.MethodWrap, HostWrap: v.HostWrap,
			Code:       takeWindow(&code, len(v.Code)),
			Calls:      takeWindow(&native, len(v.Calls)),
			Literals:   takeWindow(&lits, len(v.Literals)),
			Operations: takeWindow(&ops, len(v.Operations)),
			Captures:   takeWindow(&cells, len(v.Captures)),
		}
		if v.Calls != nil {
			f.CallPlans = takeWindow(&plans, len(v.Calls))
			for i := range v.Calls {
				f.CallPlans[i].HostCall = v.Calls[i]
			}
		}
		for pc, in := range v.Code {
			op, err := LinkInstruction(in)
			if err != nil {
				return fmt.Errorf("%s at pc %d: %w", v.Name, pc, err)
			}
			f.Code[pc] = op
		}
	}
	return img.linkDebug(p)
}

func (img *ProgramImage) linkDebug(p *Program) error {
	t := &img.DebugTypes
	if err := t.ValidateDebug(); err != nil {
		return err
	}
	var src *debugTypes
	if len(t.Roots) != 0 {
		src = &debugTypes{table: *t, refs: make([]DebugOperand, len(t.Roots))}
	}
	start := 0
	for i, fn := range p.code.Funcs {
		refs := img.Functions[i].Refs
		if len(refs) == 0 {
			continue
		}
		end := start + len(refs)
		if end > len(t.Roots) {
			return fmt.Errorf("ixgo2: missing debug types")
		}
		fn.Refs, fn.debugStart = src.refs[start:end:end], start
		for j, r := range refs {
			id := t.Roots[start+j]
			if id <= 0 || id > len(t.Nodes) || int(r.PC) >= len(fn.Code) || int(r.Src) >= fn.Size || r.Name == "" ||
				r.Function && t.Nodes[id-1].Kind != "signature" {
				return fmt.Errorf("ixgo2: invalid debug operand")
			}
			fn.Refs[j] = DebugOperand{DebugRef: r, source: src}
		}
		start = end
	}
	if start != len(t.Roots) {
		return fmt.Errorf("ixgo2: excess debug operands")
	}
	return nil
}

func (v *FunctionImage) restore(f *Function, bound map[int]*DynamicType, bindings Bindings) error {
	p := f.Module
	for j := range f.CallPlans {
		call, err := f.CallPlans[j].Link(bindings)
		if err != nil {
			return err
		}
		f.Calls[j] = call
	}
	for j := range v.Operations {
		op, err := v.Operations[j].Restore(f.Size)
		if err != nil {
			return err
		}
		f.Operations[j] = op
	}
	for i := range v.Literals {
		x := &v.Literals[i]
		if int(x.Index) >= f.Size {
			return fmt.Errorf("ixgo2: invalid literal")
		}
		if err := x.Validate(); err != nil {
			return err
		}
		val := x.Slot()
		var err error
		switch {
		case x.Reentry != nil:
			val.X, err = f.LoadCallback(x.Reentry, bindings)
		case x.Query != "":
			val.X, err = f.QueryTarget(x.Query)
		case x.Address != nil:
			val.X, err = x.Address.address(bindings)
			f.RecordAddress(x.Index, *x.Address)
		case x.Record != nil:
			val.X, err = x.Record.Restore()
		case x.Bound != 0:
			t := bound[x.Bound]
			if t == nil {
				return fmt.Errorf("ixgo2: missing bound descriptor %d", x.Bound)
			}
			val.X = t
		case x.Dynamic != nil:
			val.X, err = x.Dynamic.Restore(p, bindings)
		case x.Error != "":
			val.X, err = imageErrorTarget(x.Error)
		case x.Factory != nil:
			val.X, err = x.Factory.Link(f, x.Index, bindings)
		case x.Direct != nil:
			val.X, err = x.Direct.link(f, x.Index, bindings)
		case x.Adapter != nil:
			val.X, err = x.Adapter.link(bindings)
		case x.Method != nil:
			m := x.Method
			if m.Adapter != nil {
				return fmt.Errorf("ixgo2: unexpected adapter for method lookup")
			}
			site := MethodSite{Direct: m.Direct, Key: MethodKey{m.ID, m.Signature}}
			site.Native, err = p.imageClosure(m.Function)
			val.X = site
		case x.Select != nil:
			val.X, err = restoreSelection(x.Select)
		case x.Closure != 0:
			val.X, err = p.imageClosure(x.Closure)
		}
		if err != nil {
			return err
		}
		lit := Literal{Index: x.Index, Val: val}
		if k, ok := x.BoxedKind(); ok {
			lit.Boxed = k
			lit.Val = Slot{X: Value{val, k}.underlyingValue()}
		}
		f.Literals[i] = lit
	}
	for j, pair := range v.Captures {
		if int(pair[1]) >= f.Size {
			return fmt.Errorf("ixgo2: invalid capture")
		}
		f.Captures[j] = Capture{pair[0], pair[1]}
	}
	return v.RestoreInputs(f)
}

// Check frame-relative operands after linking all target frames.
// Cached bytecode still requires a trusted producer.
func (p *Program) validateImage() error {
	for _, f := range p.code.Funcs {
		if f.Size == 0 || len(f.Code) < 2 || f.Code[len(f.Code)-1].Op != OpUnwind {
			return fmt.Errorf("ixgo2: invalid bytecode frame for %s", f.Name)
		}
		for pc, in := range f.Code {
			if !f.ValidImageInstruction(pc, in) {
				return fmt.Errorf("ixgo2: invalid bytecode %s at pc %d: opcode %d (%d, %d, %d)", f.Name, pc, in.Op, in.D, in.A, in.B)
			}
		}
	}
	return nil
}

// A direct call supplies its argument and result widths. Indirect targets
// are dynamic, so only the starts of the two windows are known. Empty
// windows may begin at frame end. Use int arithmetic before adding widths.
func (f *Function) validImageCall(op Opcode, d, a, b int) bool {
	params, results := 0, 0
	switch op {
	case OpCall, OpGo, OpDefer:
		if a >= len(f.Module.code.Funcs) {
			return false
		}
		callee := f.Module.code.Funcs[a]
		params, results = len(callee.Params), len(callee.Results)
	default:
		if a >= f.Size {
			return false
		}
	}
	if b+params > f.Size {
		return false
	}
	// A goroutine discards results. A defer inside a range-over-func
	// writes to the source frame instead of the synthetic yield frame.
	spawn := op == OpGo || op == OpGoIndirect
	outer := f.RangeCell != 0 && (op == OpDefer || op == OpDeferIndirect)
	return spawn || outer || d+results <= f.Size
}

func (f *Function) ValidImageInstruction(pc int, in Instruction) bool {
	op := in.Op
	n, globals := f.Size, f.Module.code.GlobalCount
	if op < vm.Extension && op != vm.Host {
		return in.ValidOperands(n, globals, len(f.Code))
	}
	d, a, b := int(in.D), int(in.A), int(in.B)
	if src, full, partial := fixedOperands(op); src != 0 {
		return d+max(1, full+partial) <= n && (src&readA == 0 || a < n) && (src&readB == 0 || b < n)
	}
	da := d < n && a < n
	all := da && b < n
	switch op {
	case vm.Host:
		if a >= len(f.CallPlans) || !f.CallPlans[a].Valid(n, d) {
			return false
		}
		plan := &f.CallPlans[a]
		if plan.Table {
			return pc == 0 && b == 0 && len(f.CallPlans) == 1 && len(f.Captures) == 1 && f.Captures[0].Dst == plan.X &&
				int(plan.X) == len(f.Params) && d == int(plan.X)+1 && d+len(f.Results) <= n
		}
		if plan.Origin.Signature == awaitSignature {
			return pc == 0 && a == 0 && b == 0 && d == 0 && n == 1 && len(f.Params)+len(f.Results) == 0 && f.Code[1] == (Instruction{Op: OpChanRecv, B: Reg(ReferenceKind)})
		}
		return true
	case OpHostCallback:
		return f.validImageCallback(pc, in)
	case OpNativeQuery:
		if f.IsSelectQuery() && (len(f.Code) < 2 || f.Code[1] != (Instruction{Op: OpSelect, A: DynamicSelectMode})) {
			return false
		}
		return pc == 0 && d < n && a == 0 && b == 0 && f.validImageQuery(in.D)
	case OpBuiltin:
		return d < n && a < len(f.Operations)
	case OpGlobalAddr, OpLoadStorage:
		return d < n && a < globals
	case OpStoreStorage:
		return d < globals && a < n
	case OpCall, OpDefer, OpGo, OpIndirect, OpDeferIndirect, OpGoIndirect, OpDirectCall:
		return f.validImageCall(op, d, a, b)
	case OpClosure:
		if a >= len(f.Module.code.Funcs) || d >= n {
			return false
		}
		for _, c := range f.Module.code.Funcs[a].Captures {
			if int(c.Src) >= n {
				return false
			}
		}
		return true
	case OpUnwind:
		return pc == len(f.Code)-1 && d < pc
	case OpReturn:
		// A panic-only body may never reserve a tuple for the implicit return.
		return d+len(f.Results) <= n || d == 0 && pc == int(f.BodyEnd) && pc+2 == len(f.Code)
	case OpLookupPC:
		return d+5 <= n && a < n
	case OpMapMake:
		return da && (Kind(in.B) < mapBase || Kind(in.B).ScalarMap())
	case OpMapNext:
		return da && b <= 2 && d+b < n
	case OpMapIter:
		return da && b == 0
	case OpCheckReceiver:
		return d < n && b == 0 && (a == 0 || f.MethodWrap && d == 0 && a < n)
	case OpMapClear, OpNumGoroutine:
		return d < n && a == 0 && b == 0
	case OpDecodeRune:
		return da && b+2 <= n
	case OpSelect:
		if in.A == DynamicSelectMode {
			return d == 0 && b == 0 && pc == 1 && f.IsSelectQuery()
		}
		return d < n && a == 0 && b == 0 && f.validImageSelect(pc, in.D)
	case OpChanMake, OpChanSend, OpChanRecv, OpChanRecvOK, OpChanClose, OpChanLen, OpChanCap:
		return da && (op != OpChanRecvOK || d+2 <= n) && slices.Contains(channelElements[:], Kind(in.B))
	case OpSetFinalizer:
		return f.Module.code.Finalizers && a < n && b < n
	case OpHeapObject:
		return f.Module.code.Finalizers && da
	case OpGosched:
		return d == 0 && a == 0 && b == 0
	case OpYield, OpDrain, OpGC, OpGoexit:
		return true
	case OpReflectCall:
		return n >= 2 && d <= 1
	case OpArrayZero:
		k := immediateKind(in.A, in.B)
		return d < n && k.validArray() && !k.RecordArray()
	case OpRecover, OpRangeOpen, OpRangeEnter, OpRangeClose:
		return d < n
	case OpLocalAddr, OpArrayView, OpArrayAddr, OpRangeLeave:
		return da
	case OpCapturePCs, OpSwitchStack, OpResolveMethod, OpChanEqual:
		return all

	}
	if op >= OpSequence {
		index := int((op - OpSequence) / SeqStride)
		return all && index < len(sequences) && sequences[index].Step != nil && (op-OpSequence)%SeqStride <= seqAppend
	}
	// Host adapters and process-local operations have
	// no serialized backing tables in this format.
	return false
}
