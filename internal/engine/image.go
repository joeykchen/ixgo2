package engine

import (
	"fmt"
	"go/token"
	"reflect"
	"strings"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
)

type ProgramImage struct {
	FunctionIDs         map[Reg]Reg `ixb:"-"` // assigned during entry selection, used only by the writer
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
	Classes             *bytecode.ClassPlan
	GroupShapes         []ImageRecord
}

type FunctionImage struct {
	Calls                                        []HostCall
	Operations                                   []ImageOperation
	Name, Qualified                              string
	Entry                                        token.Pos
	Size                                         int
	BodyEnd, RangeCell                           Reg
	Params, Results                              []Kind
	Code                                         []Instruction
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

// imageLinker owns the shared identities for a single load. Function
// literals, exported results and reflection refer to the same descriptors.
type imageLinker struct {
	p         *Program
	bindings  Bindings
	types     map[int]*DynamicType
	views     []Type
	contracts map[string]reflect.Method
}

// Link takes ownership of the decoded image. Execution plans are built
// only after validating all function references.
func (img *ProgramImage) Link(fs *token.FileSet, header [bytecode.HeaderSize]byte, opt LoadOptions, bindings Bindings, scopes map[string][]ScopedExit) (*Program, error) {
	if err := img.Classes.Validate(); err != nil {
		return nil, err
	}
	p, err := img.initProgram(fs, header, opt)
	if err != nil {
		return nil, err
	}
	if err := img.initFunctions(p); err != nil {
		return nil, err
	}
	if img.Symbols != nil && !img.Symbols.ReflectionOnly {
		p.code.Symbols = &HostSymbols{Methods: map[*Function]string{}}
	}
	link := imageLinker{p: p, bindings: bindings, types: make(map[int]*DynamicType)}
	if err := link.linkExports(img.Exports, opt); err != nil {
		return nil, err
	}
	if err := img.Symbols.restore(&link); err != nil {
		return nil, err
	}
	// Resolve function references only after allocating the full table.
	for j := range img.Functions {
		if err := img.Functions[j].restore(p.code.Funcs[j], &link); err != nil {
			return nil, err
		}
	}
	if err := img.Symbols.linkAdapters(&link); err != nil {
		return nil, err
	}
	if err := p.code.ValidateClasses(); err != nil {
		return nil, err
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

// Install global storage and named entry points before resolving references.
func (img *ProgramImage) initProgram(fs *token.FileSet, header [bytecode.HeaderSize]byte, opt LoadOptions) (*Program, error) {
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
	var zeros []Fields
	if len(img.GroupShapes) != 0 {
		if img.Classes == nil || len(img.Classes.Groups) == 0 || len(img.GroupShapes) != len(img.Classes.Works) {
			return nil, fmt.Errorf("ixgo2: invalid group layouts")
		}
		zeros = make([]Fields, len(img.GroupShapes))
		for j, rows := range img.GroupShapes {
			if len(rows) == 0 {
				continue
			}
			shape, err := rows.Restore()
			if err != nil || len(shape.Zero) != len(img.Classes.Works[j].Fields) {
				return nil, fmt.Errorf("ixgo2: invalid group layout %d", j)
			}
			zeros[j] = shape.Zero
		}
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
		Classes:      img.Classes.Clone(),
		groupZeros:   zeros,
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
	return p, nil
}

// Install all frames and call records before linking literals. A factory
// may reference a wrapper later in the image.
func (img *ProgramImage) initFunctions(p *Program) error {
	var calls, literals, operations, captures, inputs int
	for j := range img.Functions {
		f := &img.Functions[j]
		if f.Size < len(f.Params) || f.Size > 1<<16 || int(f.RangeCell) > f.Size ||
			len(f.Code) == 0 || len(f.Code) > MaxInstructions || len(f.Code) != len(f.Locations) || int(f.BodyEnd) > len(f.Code) {
			return fmt.Errorf("ixgo2: invalid function %s", f.Name)
		}
		if err := checkCode(f.Code, f.Name); err != nil {
			return err
		}
		calls += len(f.Calls)
		literals += len(f.Literals)
		operations += len(f.Operations)
		captures += len(f.Captures)
		inputs += f.inputSlots()
	}
	functions := make([]Function, len(img.Functions))

	plans := make([]HostCallPlan, calls)
	native := make([]NativeCall, calls)
	lits := make([]Literal, literals)
	ops := make([]operation, operations)
	cells := make([]Capture, captures)
	params := make([]ParamBinding, inputs)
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
			Code:       v.Code,
			Calls:      takeWindow(&native, len(v.Calls)),
			Literals:   takeWindow(&lits, len(v.Literals)),
			Operations: takeWindow(&ops, len(v.Operations)),
			Captures:   takeWindow(&cells, len(v.Captures)),
			inputs:     optionalWindow(&params, v.inputSlots()),
		}
		if v.Calls != nil {
			f.CallPlans = takeWindow(&plans, len(v.Calls))
			for i := range v.Calls {
				f.CallPlans[i].HostCall = v.Calls[i]
			}
		}
		if !bytecode.ValidDebugRefs(v.Refs, len(f.Code), f.Size) {
			return fmt.Errorf("ixgo2: invalid debug operand in %s", f.Name)
		}
	}
	return nil
}

func (v *FunctionImage) restore(f *Function, link *imageLinker) error {
	var last Host
	for j := range f.CallPlans {
		call, err := f.CallPlans[j].link(link, &last)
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
		if err := v.Literals[i].restore(f, &f.Literals[i], link); err != nil {
			return err
		}
	}
	for j, pair := range v.Captures {
		if int(pair[1]) >= f.Size {
			return fmt.Errorf("ixgo2: invalid capture")
		}
		f.Captures[j] = Capture{pair[0], pair[1]}
	}
	return v.RestoreInputs(f)
}

// BindInput needs slots only through the last bound parameter. All three
// tables use one-based positions, validated separately by RestoreInputs.
func (v *FunctionImage) inputSlots() int {
	var n int
	if l := len(v.Pointers); l != 0 {
		n = max(n, v.Pointers[l-1].Arg)
	}
	if l := len(v.Streams); l != 0 {
		n = max(n, v.Streams[l-1].Arg)
	}
	for j := len(v.Signatures) - 1; j > n; j-- {
		if v.Signatures[j] != 0 {
			n = j
			break
		}
	}
	return min(n, len(v.Params))
}

func (v *FunctionImage) RestoreInputs(f *Function) error {
	if len(v.Signatures) > 0 {
		if len(v.Signatures) != len(f.Params)+1 || v.Signatures[0] < 0 {
			return fmt.Errorf("ixgo2: invalid signature table for %s", f.Name)
		}
		f.SignatureID = v.Signatures[0]
		for j, id := range v.Signatures[1:] {
			if id < 0 || (id != 0) != (f.Params[j] == Callable) {
				return fmt.Errorf("ixgo2: invalid callback argument %d for %s", j+1, f.Name)
			}
			if id != 0 {
				f.BindInput(j, ParamBinding{Callback: id})
			}
		}
	}
	prev := 0
	for _, a := range v.Pointers {
		if a.Arg <= prev || a.Arg > len(f.Params) || f.Params[a.Arg-1] != PointerKind || !a.Elem.pointerElement() {
			return fmt.Errorf("ixgo2: invalid pointer argument %d for %s", a.Arg, f.Name)
		}
		f.BindInput(a.Arg-1, ParamBinding{Pointer: a.Elem})
		prev = a.Arg
	}
	prev = 0
	for _, a := range v.Streams {
		s := streamMethods[a.Method]
		if a.Arg <= prev || a.Arg > len(f.Params) || f.Params[a.Arg-1] != InterfaceKind || s == nil {
			return fmt.Errorf("ixgo2: invalid stream argument %d for %s", a.Arg, f.Name)
		}
		f.BindInput(a.Arg-1, ParamBinding{Stream: s})
		prev = a.Arg
	}
	return nil
}

// The image field limit also applies to builds without memoization.
const MaxMemoArgs = 4

// A missing receiver and an empty struct require different cache keys.
type imageMemoReceiver struct{ Fields []Kind }

func (v *imageMemoReceiver) valid(f *Function) bool {
	if len(f.Params) == 0 || f.Params[0] != Structure || len(v.Fields) > MaxMemoArgs {
		return false
	}
	for _, k := range v.Fields {
		switch k.StorageKind() {
		case Integer, Floating, Boolean:
		default:
			return false
		}
	}
	return true
}

func (img *ProgramImage) restoreMemo(p *Program) error {
	active := false
	for j := range img.Functions {
		item := &img.Functions[j]
		active = active || item.Memo
		if r := item.MemoReceiver; r != nil {
			fn := p.code.Funcs[j]
			if !r.valid(fn) {
				return fmt.Errorf("ixgo2: invalid memo receiver for %s", fn.Name)
			}
			// Older images may include fields for unselected methods.
			if item.Memo {
				p.code.SetMemoFields(fn.ID, append([]Kind{}, r.Fields...))
			}
		}
	}
	if !active {
		return nil
	}
	if !MemoEnabled {
		return ErrMemoDisabled
	}
	// Reuse the compiler's purity and recursion checks only after all calls
	// have been linked. No cache entries or previous activation state survive.
	if !p.code.Tracing && !p.code.Finalizers {
		planMemo(p, func(id Reg) bool { return img.Functions[id].Memo })
	}
	for j, fn := range p.code.Funcs {
		if fn.Memo != img.Functions[j].Memo {
			return fmt.Errorf("ixgo2: invalid memo plan for %s", fn.Name)
		}
	}
	return nil
}
