package engine

import (
	"fmt"
	"go/token"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
)

// AssertionSite keeps diagnostic type names off ordinary register values.
type AssertionSite struct {
	Target  *DynamicType
	From    string
	Discard bool
}

type Literal struct {
	Index Reg
	Boxed Kind // built-in scalar carried in val.X, reconstructed when loading bytecode
	Val   Slot
}

type intLiteral struct {
	index Reg
	val   int
}

const (
	FastNone uint8 = iota
	FastLeaf
	fastGuardExit
	fastSetter
	fastHostLeaf
	fastHostMethod
	fastScope
	fastBlock
	fastForward
	fastContext
)

type boundHostCall struct {
	invoke HostInvoker
	site   HostCallSite
	layout *hostLayout
}

// Closures can outlive the compilation that assigned their call targets.
// Embed the three parts by value so a call needs no extra pointer loads.
type Function struct {
	Module         *Program
	Name           string
	ID             Reg
	nativeCallback bool // Private wrappers have no script function identity.
	PriorInit      bool // Already run in the live REPL. Fresh instances run it again.
	FunctionCode
	FunctionDebug
	ExecutionPlan
}

// The compiler and image loader build the same register layout. After
// linking, observers and serialization always read these instructions.
type FunctionCode struct {
	Size                                   int
	BodyEnd                                Reg // exclusive end of user code, before implicit return and unwinding
	RangeCell                              Reg // one-based register holding the range loop state, only in a yield function
	Atomic, Variadic, MethodWrap, HostWrap bool
	SignatureID                            int // type of this function when passed as a value
	Params, Results                        []Kind
	inputs                                 []ParamBinding
	Code                                   []Instruction
	Literals                               []Literal
	Captures                               []Capture
	addresses                              map[Reg]HostOrigin
	Calls                                  []NativeCall
	CallPlans                              []HostCallPlan
	Operations                             []operation
}

type FunctionDebug struct {
	Qualified string
	Entry     token.Pos
	Locations []token.Pos
	Refs      []DebugRef
}

// Plans are rebuilt for each link. Only functions with specialized opcodes
// need a second instruction stream. Neither stream changes during execution.
type ExecutionPlan struct {
	Exec      []Instruction
	initLits  *literalInit
	resetRegs []Reg
	hostCalls []boundHostCall
	*fusedCalls
	rangeCalls map[Reg]*rangeBlock
	Leaf       *leafPlan
	HostLeaf   *hostLeaf
	setter     *fieldSetter
	GuardExit  *returnGuard
	scopeExits map[*Function]exitPlan
	WordNext   *Function // unique target of all direct calls, if any
	memoPlan
	localCount             Reg
	FastKind               uint8
	Scalar, Reusable, Memo bool
	readReceiver           bool
	entryFrames            uint8 // initial capacity, independent of the task limit
	framePlan              plan.Frame
}

// Only fused chains and guards need these extra tables.
// The corresponding opcodes are installed in Exec at the same time.
type fusedCalls struct {
	chains     []hostChain
	guardCalls []guardCall
}

type literalInit struct {
	ints  []intLiteral
	other []Literal
}

func (fn *Function) ExecutionCode() []Instruction {
	if fn.Exec != nil {
		return fn.Exec
	}
	return fn.Code
}

func (fn *Function) ensureExec() []Instruction {
	if fn.Exec == nil {
		fn.Exec = slices.Clone(fn.Code)
	}
	return fn.Exec
}

// Builtins with extra operands bind once and keep script panic semantics.
type OperationPlan interface {
	bind() func([]Slot)
	valid(int) bool
}

type operation struct {
	run  func([]Slot)
	plan OperationPlan
}

func MakeOperation(plan OperationPlan) operation {
	return operation{run: plan.bind(), plan: plan}
}

// A direct call supplies its argument and result widths. Indirect targets
// are dynamic, so only the starts of the two windows are known. Empty
// windows may begin at frame end. Use int arithmetic before adding widths.
func (f *Function) validCall(op Opcode, d, a, b int) bool {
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

type Capture struct{ Src, Dst Reg }

type Closure struct {
	Fn     *Function
	cells  []any // *Slot or *heapObject
	inline [2]any
}

// Immediate and retained closures use the same location. The slot address
// alone would lose the allocation identity when &x is taken in a closure.
func captureCell(x any) *Slot {
	if p, ok := x.(*Slot); ok {
		return p
	}
	return &x.(*heapObject).cell
}

// A cached register window may retain other lanes from a previous call.
// A clean stack only needs the pointer write.
func (cl *Closure) install(regs []Slot, reset bool) {
	for i, cell := range cl.cells {
		dst := &regs[cl.Fn.Captures[i].Dst]
		if reset {
			*dst = Slot{X: cell}
		} else {
			dst.X = cell
		}
	}
}

// Public function results remain bound to the original script instance.
func (i *Instance) expose(s Slot, k Kind) (Value, error) {
	// Go registers are statically typed. Supply a canonical public value
	// even when the result came from a zero slot or a host adapter.
	switch k {
	case AnyKind, ErrorKind:
		if v, ok := s.X.(*scriptBox); ok {
			if !v.initialized() {
				return Value{}, fmt.Errorf("uninitialized script interface value")
			}
			if k != AnyKind || len(i.exposedMethods(v)) == 0 && i.boxBinding(v) == nil {
				return Value{}, fmt.Errorf("%s values are script-only", v.typ.Name)
			}
		}
	case Integer:
		return Int(s.I), nil
	case Floating:
		return Float(s.Float()), nil
	case Boolean:
		return Bool(s.Bool()), nil
	case Text:
		return String(s.Text()), nil
	case Callable:
		if s.X == nil {
			return Value{s, k}, nil
		}
		cl := s.X.(*Closure)
		f, err := BindFunction(i, cl.Fn)
		if err != nil {
			return Value{}, err
		}
		f.state.env = cl
		s.X = f
	}
	return Value{s, k}, nil
}

func (v *scriptBox) initialized() bool {
	return v != nil && v.typ != nil
}

// BindCallback binds a Go function matching a script callback parameter
// or recovers a script function carried through a host interface.
// The result can be passed back to a script or called via Value.Func.
func (i *Instance) BindCallback(value any) (Value, error) {
	if i == nil || i.program == nil {
		return Value{}, fmt.Errorf("expected an instance")
	}
	if fn := reflect.ValueOf(value); fn.Kind() == reflect.Func && !fn.IsNil() {
		return i.bindNativeCallback(value)
	}
	v, _ := value.(*scriptBox)
	if !v.initialized() || v.typ.Kind != Callable || v.value.X == nil {
		return Value{}, fmt.Errorf("expected a non-nil function")
	}
	if v.owner != i {
		return Value{}, fmt.Errorf("function belongs to another instance")
	}
	return i.expose(v.value, Callable)
}

func (i *Instance) exposedMethods(v *scriptBox) methodList {
	if i.program.code.Symbols == nil || !v.initialized() || v.owner != i {
		return nil
	}
	return v.currentType().listedMethods()
}

// BindMethod looks up an exported method when ExposeMethods is enabled.
// Pass Value.Interface on a Named receiver or a script result of type any.
// Call the bound method with Value.Func or pass it to a script callback parameter.
func (i *Instance) BindMethod(receiver any, name string) (Value, error) {
	return BindDeclaredMethod(i, receiver, name, "")
}

func BindDeclaredMethod(i *Instance, receiver any, name, identity string) (Value, error) {
	v, _ := receiver.(*scriptBox)
	methods := i.exposedMethods(v)
	if m, _ := methods.find(name); m != nil {
		if m.Wrapper != nil && (identity == "" || i.program.code.Symbols.Methods[m.Wrapper] == identity) {
			return i.expose(m.bound(&v.value), Callable)
		}
	}
	return Value{}, fmt.Errorf("no exported method %q on this instance's receiver", name)
}

type MethodSite struct {
	Direct bool
	Key    MethodKey
	Native *Closure
}

func (m MethodSite) resolve(i *Instance, x any) (Slot, Slot) {
	if x == nil {
		panic(nilPointerError{})
	}
	if v := i.checkedBox(x); v != nil {
		impl := v.currentType().Methods[m.Key]
		target := impl.Body
		if m.Direct {
			if impl.Direct != nil {
				return Slot{X: impl.Direct}, v.value
			}
			if impl.Promoted != nil {
				target = impl.Promoted
			}
		}
		if target != nil {
			return Slot{X: target}, v.typ.copy(v.value)
		}
	} else if m.Native != nil {
		return Slot{X: m.Native}, Slot{X: x}
	}
	panic("unsupported interface method " + m.Key.ID)
}

func QueryFrameName(name string) string { return "<native." + name + ">" }

// Host calls may pass the final slice explicitly. Without a tail the
// zero slot represents a nil slice, distinct from an empty explicit slice.
func (caller *Func) variadicArg(args []Value) (Slot, error) {
	f := caller.state.Entry
	k := f.Params[len(f.Params)-1]
	if len(args) == 0 {
		return Slot{}, nil
	}
	if len(args) == 1 && args[0].k == k {
		return args[0].slot, nil
	}
	if len(args) > MaxElements {
		return Slot{}, fmt.Errorf("%s: too many variadic arguments", f.Name)
	}
	if k == AnySlice {
		tail := make([]any, len(args))
		for i, v := range args {
			arg, ok := caller.state.Instance.interfaceArg(v)
			if !ok {
				return Slot{}, fmt.Errorf("%s: cannot box %s as a variadic argument", f.Name, v.k)
			}
			tail[i] = arg
		}
		return Slot{X: tail}, nil
	}
	seq := k.Sequence()
	values := seq.array.zero(len(args))
	for i, arg := range args {
		if arg.k != seq.Elem {
			return Slot{}, fmt.Errorf("%s argument %d: expected %s, got %s", f.Name, len(f.Params)+i, seq.Elem, arg.k)
		}
		seq.assign(values, i, arg.slot)
	}
	return Slot{X: values}, nil
}

// Only callbacks, scalar pointers and streams need metadata beyond their kind.
type ParamBinding struct {
	Pointer  Kind
	Stream   *StreamMethod
	Callback int
}

func (p ParamBinding) goType() reflect.Type {
	if p.Stream != nil {
		return p.Stream.GoType
	}
	return reflect.TypeOf(p.Pointer.nilPointer())
}

func (f *FunctionCode) BindInput(index int, input ParamBinding) {
	if index >= len(f.inputs) {
		f.inputs = slices.Grow(f.inputs, index+1-len(f.inputs))[:index+1]
	}
	f.inputs[index] = input
}

func (f *FunctionCode) Input(index int) ParamBinding {
	if index < len(f.inputs) {
		return f.inputs[index]
	}
	return ParamBinding{}
}

// Named functions and escaping closures share the same host boundary.
func BindFunction(i *Instance, f *Function) (*Func, error) {
	if err := f.checkBind(); err != nil {
		return nil, err
	}
	return NewFunc(i, f), nil
}

func (f *Function) checkBind() error {
	for j, k := range f.Params {
		if k.ScriptOnly() && f.Input(j).goType() == nil {
			return fmt.Errorf("%s argument %d: %s is script-only", f.Name, j+1, k)
		}
	}
	for j, k := range f.Results {
		if k.ScriptOnly() {
			return fmt.Errorf("%s result %d: %s is script-only", f.Name, j+1, k)
		}
	}
	return nil
}

func (f *Func) argumentError(index int, want any, v Value) error {
	return fmt.Errorf("%s argument %d: expected %s, got %s", f.state.Entry.Name, index+1, want, v.Type())
}

func (f *Func) prepareArgs(args []Value) ([]Value, error) {
	n := len(f.state.Entry.Params)
	if f.state.Entry.Variadic {
		n--
		if len(args) < n {
			return nil, fmt.Errorf("%s expects at least %d arguments, got %d", f.state.Entry.Name, n, len(args))
		}
	} else if len(args) != n {
		return nil, fmt.Errorf("%s expects %d arguments, got %d", f.state.Entry.Name, n, len(args))
	}
	for j, v := range args[:n] {
		k := f.state.Entry.Params[j]
		if k == PointerKind {
			want := f.state.Entry.Input(j).Pointer
			if v.k != HostPointer || !want.matchesPointer(v.slot.X) {
				return nil, f.argumentError(j, reflect.TypeOf(want.nilPointer()), v)
			}
		} else if k == InterfaceKind {
			want := f.state.Entry.Input(j).Stream
			if v.k != AnyKind || v.slot.X != nil && !want.accepts(v.slot.X) {
				return nil, f.argumentError(j, want.GoType, v)
			}
		} else if !k.accepts(v.k) {
			return nil, f.argumentError(j, k, v)
		} else if k == Callable {
			if err := f.checkCallback(j, v); err != nil {
				return nil, err
			}
		}
	}
	if f.state.Entry.Variadic {
		last, err := f.variadicArg(args[n:])
		if err != nil {
			return nil, err
		}
		f.state.Regs[n] = last
		args = args[:n]
	}
	return args, nil
}

func (f *Func) checkCallback(index int, v Value) error {
	cb := v.Func()
	if cb != nil && cb.state.Entry == nil {
		return fmt.Errorf("%s argument %d: %w", f.state.Entry.Name, index+1, ErrReleased)
	}
	if cb == nil || cb.state.env == nil {
		return fmt.Errorf("%s argument %d: expected non-nil script function", f.state.Entry.Name, index+1)
	}
	if cb.state.Instance != f.state.Instance {
		return fmt.Errorf("%s argument %d: function belongs to another instance", f.state.Entry.Name, index+1)
	}
	want := f.state.Entry.Input(index).Callback
	if want == 0 || want != cb.state.Entry.SignatureID {
		return fmt.Errorf("%s argument %d: incompatible function signature", f.state.Entry.Name, index+1)
	}
	return nil
}
