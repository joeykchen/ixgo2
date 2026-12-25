package engine

import (
	"fmt"
	"go/token"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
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
	Symbols             *imageSymbols
	ScopeDigests        []string
	Target              string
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
	if os, arch, ok := strings.Cut(img.Target, "/"); !ok || os == "" || arch == "" || strings.Contains(arch, "/") {
		return nil, fmt.Errorf("ixgo2: invalid image target %q", img.Target)
	}
	if img.Globals < 0 || img.Globals > 1<<16 || len(img.Functions) > MaxFunctions {
		return nil, fmt.Errorf("ixgo2: invalid program size")
	}
	ids, err := bytecode.CallbackIDs(img.CallbackIDs)
	if err != nil {
		return nil, err
	}
	p := newProgram(Code{
		CallbackIDs:  ids,
		ImageHeader:  header,
		Target:       img.Target,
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
			len(f.Code) == 0 || len(f.Code) > MaxInstructions || len(f.Code) != len(f.Locations) || int(f.BodyEnd) > len(f.Code) {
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
		f.FunctionDebug = FunctionDebug{Qualified: v.Qualified, Entry: v.Entry, Locations: v.Locations, Refs: v.Refs}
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
		if !bytecode.ValidDebugRefs(v.Refs, len(f.Code), f.Size) {
			return fmt.Errorf("ixgo2: invalid debug operand in %s", f.Name)
		}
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
