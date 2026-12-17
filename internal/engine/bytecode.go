package engine

import (
	"go/token"
	"slices"

	"github.com/goplus/ixgo2/internal/vm"
)

type Reg = uint16

type Slot = vm.Value

type Opcode = vm.ExecOpcode

type Instruction = vm.Instruction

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
	fastScope
)

type boundHostCall struct {
	invoke HostInvoker
	site   HostCallSite
	layout *hostLayout
}

// Closures can outlive the compilation that assigned their call targets.
// Embed the three parts by value so a call needs no extra pointer loads.
type Function struct {
	Module *Program
	Name   string
	ID     Reg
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
	Qualified  string
	Entry      token.Pos
	Locations  []token.Pos
	Refs       []DebugOperand
	debugStart int // first reference in the loaded type table
}

// Plans are rebuilt for each link. Only functions with specialized opcodes
// need a second instruction stream. Neither stream changes during execution.
type ExecutionPlan struct {
	Exec       []Instruction
	intLits    []intLiteral
	otherLits  []Literal
	resetRegs  []Reg
	hostCalls  []boundHostCall
	chains     []hostChain
	guardCalls []guardCall
	Leaf       *leafPlan
	HostLeaf   *hostLeaf
	setter     *fieldSetter
	GuardExit  *returnGuard
	scopeExits map[*Function]exitPlan
	WordNext   *Function // unique target of all direct calls, if any
	memoPlan
	FastKind               uint8
	Scalar, Reusable, Memo bool
	framePlan              framePlan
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

const (
	OpCall       = vm.Call
	OpReturn     = vm.Return
	OpNarrow     = vm.Narrow
	OpFloat32    = vm.Float32
	OpShiftCount = vm.ShiftCount
	OpCopyRecord = vm.CopyRecord
	OpGetField   = vm.GetField
	OpFieldAddr  = vm.FieldAddr
	OpReadRef    = vm.ReadRef
	OpWriteRef   = vm.WriteRef
)

// Remaining scheduler instructions follow the shared instructions.
const (
	OpYield Opcode = vm.Scheduler + iota
	OpSwitchStack
	OpCapturePCs
	OpLookupPC
	OpHeapObject
	OpSetFinalizer
	OpGC
	OpExit
	opGoexit
	opLenS
	// Keep each direct slice group in sequenceCodes order.
	opLenI
	opCapI
	opMakeI
	opGetI
	opSetI
	opNilI
	opAppendI
	opLenF
	opCapF
	opMakeF
	opGetF
	opSetF
	opNilF
	opAppendF
	opLenByte
	opCapByte
	opMakeByte
	opGetByte
	opSetByte
	opNilByte
	opAppendByte
	opLenRune
	opCapRune
	opMakeRune
	opGetRune
	opSetRune
	opNilRune
	opAppendRune
	opLenBool
	opCapBool
	opMakeBool
	opGetBool
	opSetBool
	opNilBool
	opAppendBool
	opLenString
	opCapString
	opMakeString
	opGetString
	opSetString
	opNilString
	opAppendString
	opLenAny
	opCapAny
	opMakeAny
	opGetAny
	opSetAny
	opNilAny
	opAppendAny
	opUDiv
	opURem
	opUShr
	OpULt
	opULe
	OpU2F
	OpF2U
	OpIntegerString
	opStringByte
	OpStringBytes
	OpStringRunes
	OpBytesString
	OpRunesString
	OpDecodeRune
	OpMapMake
	OpMapGet
	OpMapGetOK
	OpMapSet
	OpMapDelete
	OpMapLen
	OpMapIter
	OpMapNext
	OpMapClear
	OpNilRef
	OpBox
	OpReadCell
	OpWriteCell
	OpClosure
	OpIndirect
	OpNewRecord
	OpInitField
	OpLocalAddr
	OpGlobalAddr
	OpPointerEqual
	OpDefer
	OpDeferIndirect
	OpGo
	OpGoIndirect
	OpDrain
	OpUnwind
	OpPanic
	OpRecover
	OpInterfaceEqual
	OpInterfaceBox
	OpResolveMethod
	OpNativeQuery
	OpHostCallback
	OpReflectCall
	OpDirectCall
	OpAssert
	OpAssertOK
	OpArrayView
	OpArrayAddr
	OpLoadStorage
	OpStoreStorage
	OpArrayZero
	OpArrayEdit
	OpArrayRead
	OpArrayEqual
	OpChanMake
	OpChanSend
	OpChanRecv
	OpChanRecvOK
	OpChanClose
	OpChanLen
	OpChanCap
	OpChanEqual
	OpSelect
	OpRangeOpen
	OpRangeEnter
	OpRangeLeave
	OpRangeClose
	OpComplex
	OpComplex64
	OpReal
	OpImag
	OpCAdd
	OpCSub
	OpCMul
	OpCDiv
	OpCNeg
	OpCEq
	OpCNe
	OpCheckReceiver
	OpBuiltin
	// Keep hot runtime-only cases near the core for dense VM dispatch.
	// They have no wire codes and appear only in linked execution plans.
	OpHostChain
	OpGuardCall
	OpDirectHost
	OpSequence // typed sequence operations start here
)

const (
	OpMemoCall Opcode = 0xfff0 + iota
	OpMemoReturn
	OpMemoWriteRef
)

type GlobalOps struct{ Load, Store Opcode }

// Link takes ownership of the compiler output. Both compilation and loading
// finalize execution plans once, before the program is shared by instances.
func Link(code *Code, scopes map[string][]ScopedExit) *Program {
	p := newProgram(*code)
	for _, fn := range code.Funcs {
		fn.Module = p
	}
	if code.MemoFields != nil && !code.Tracing && !code.Finalizers {
		planMemo(p, nil)
	}
	planExecution(p, scopes)
	return p
}

// Compute eligibility after linking hosts and resolving memoization.
// Propagate mixed layouts to every caller, including through cycles.
func planExecution(p *Program, scopes map[string][]ScopedExit) {
	p.planScopes(scopes)
	callers := make([][]Reg, len(p.code.Funcs))
	var mixed []Reg
	for _, fn := range p.code.Funcs {
		fn.framePlan = fn.scalarCode(callers)
		fn.Scalar = fn.framePlan.cause == 0
		vm.PlanCopies(fn.Code)
		if fn.Memo {
			fn.installMemoOps()
		}
		if !fn.Scalar {
			mixed = append(mixed, fn.ID)
		}
	}
	if !p.code.Tracing && !p.code.Finalizers {
		p.planCalls()
	}
	for len(mixed) > 0 {
		id := mixed[0]
		mixed = mixed[1:]
		for _, caller := range callers[id] {
			if fn := p.code.Funcs[caller]; fn.Scalar {
				fn.Scalar = false
				fn.framePlan = framePlan{cause: slotCallee, index: id}
				mixed = append(mixed, caller)
			}
		}
	}
}

func immediateKind(lo, hi Reg) Kind { return Kind(lo) | Kind(hi)<<16 }

// Count direct recursion only if the entire body is read-only and
// contains no calls to other functions.
func (fn *Function) SelfCalls(receiver bool) int {
	n := 0
	if !fn.readOnlyCalls(receiver, func(id Reg) bool {
		n++
		return id == fn.ID
	}) {
		return 0
	}
	return n
}

// The caller checks the call targets. The shared instruction whitelist
// excludes stores, address-taking, host effects and indirect calls.
func (fn *Function) readOnlyCalls(receiver bool, visit func(Reg) bool) bool {
	for _, in := range fn.Code[:fn.BodyEnd] {
		switch in.Op {
		case OpCall:
			if !visit(in.A) {
				return false
			}
		case OpGetField, OpCopyRecord:
			if !receiver {
				return false
			}
		case vm.Move, OpFloat32, OpNarrow, OpReturn:
		default:
			if in.Op > vm.Zero || !in.Op.Scalar() {
				return false
			}
		}
	}
	return true
}

func MakeOperation(plan OperationPlan) operation {
	return operation{run: plan.bind(), plan: plan}
}
