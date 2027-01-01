package engine

import (
	"fmt"
	"go/token"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// CanMemoize keeps receiver key emission and source linking in sync.
// Instrumentation and finalizer callbacks must observe the original calls.
func (code *Code) CanMemoize() bool {
	return MemoEnabled && code.Tracker == nil && !code.Tracing && !code.Finalizers
}

// Link takes ownership of the compiler output. Both compilation and loading
// finalize execution plans once, before the program is shared by instances.
func Link(code *Code, scopes map[string][]ScopedExit, memoize bool) *Program {
	p := newProgram(*code)
	for _, fn := range code.Funcs {
		fn.Module = p
	}
	if memoize && code.CanMemoize() {
		planMemo(p, nil)
	} else {
		p.code.MemoFields = nil
	}
	planExecution(p, scopes)
	return p
}

// Both link paths have resolved host bindings and memoization at this point.
func planExecution(p *Program, scopes map[string][]ScopedExit) {
	p.planFrames()
	if p.code.Tracing || p.code.Finalizers {
		return
	}
	p.planScopes(scopes)
	p.planCalls()
}

// Propagate mixed layouts to every caller, including through cycles.
// Copy annotations must be ready before any pass clones the execution code.
func (p *Program) planFrames() {
	// A native call can fire an enclosing host's callback, even when
	// execution started outside that host and resumed inside it. Pick a
	// suspendable layout at link time, before any registers are live.
	// BindCallback can also create a wrapper after linking.
	callbacks := slices.ContainsFunc(p.code.Funcs, (*Function).mayReenter) ||
		hostabi.HasCallbackInput(p.code.CallbackIDs)
	callers := make(plan.Callers, len(p.code.Funcs))
	// Keep the propagation queue on the stack for small call graphs.
	mixed := make([]Reg, 0, 16)
	for _, fn := range p.code.Funcs {
		fn.framePlan = fn.scalarCode(callers, callbacks)
		if fn.framePlan.Cause != 0 {
			mixed = append(mixed, fn.ID)
		}
	}
	callers.Propagate(mixed, func(id Reg) *plan.Frame { return &p.code.Funcs[id].framePlan })
	for _, fn := range p.code.Funcs {
		fn.Scalar = fn.framePlan.Cause == 0
		vm.PlanCopies(fn.Code)
		fn.planRuntimeHosts(p.code.Tracing && !p.code.Finalizers)
		if fn.Memo {
			fn.installMemoOps()
		}
	}
}

// A caller may precede its callees. Resolve leaves before matching adapters,
// then choose all call targets before specializing any caller's instructions.
func (p *Program) planCalls() {
	funcs := p.code.Funcs
	splitLiterals(funcs)
	hasGuards := false
	for _, fn := range funcs {
		fn.Leaf = fn.planLeaf(nil)
		fn.readReceiver = fn.Leaf == nil && fn.canReadReceiver()
		if fn.Leaf == nil {
			continue
		}
		if fn.Scalar {
			p.planWordLeaf(fn)
		}
		hasGuards = hasGuards || fn.Leaf.Guard != nil
	}

	var producers []*hostLeaf
	hasGuardExits := false
	for _, fn := range funcs {
		fn.HostLeaf = fn.planHostLeaf()
		fn.setter = fn.planFieldSetter()
		fn.GuardExit = fn.planReturnGuard()
		fn.FastKind = fn.fastKind()
		hasGuardExits = hasGuardExits || fn.FastKind == fastGuardExit
		if producer := fn.recordAdapter(); producer != nil {
			if producers == nil {
				producers = make([]*hostLeaf, len(funcs))
			}
			producers[fn.ID] = producer
		}
	}

	var reuse plan.ReuseAnalysis
	scanChains := producers != nil || hasGuards || hasGuardExits
	for _, fn := range funcs {
		if scanChains && !fn.Memo {
			fn.planHostChains(producers, hasGuardExits)
		}
		tryReuse := fn.planLocalOps()
		fn.planLocalStorage()
		fn.planFrameCells()
		fn.planAggregateReads()
		if tryReuse {
			fn.planReusable(&reuse)
		}
		fn.planComparisons()
	}
	// Only direct callers need another look. Keep the usual reserve for
	// cycles and deeper calls, independent of function declaration order.
	for _, fn := range funcs {
		if fn.entryFrames != 2 {
			continue
		}
		for _, in := range fn.Code {
			if in.Op == OpCall && funcs[in.A].entryFrames != 1 {
				fn.entryFrames = initialFrameCapacity
				break
			}
		}
	}
}

// Only omit snapshots whose sole consumer runs in the same batch. The
// remaining original instructions serve short budgets and branch entries.
func (fn *Function) planAggregateReads() {
	if fn.Scalar {
		return
	}
	dead := fn.backwardLiveness()
	for pc := len(fn.Code) - 1; pc > 0; pc-- {
		fn.planAggregateInstruction(pc, dead)
	}
}

func (fn *Function) planAggregateInstruction(pc int, dead func(Reg, int) bool) {
	in := fn.Code[pc]
	switch in.Op {
	case OpBuiltin:
		if int(in.A) >= len(fn.Operations) {
			return
		}
		eq, ok := fn.Operations[in.A].plan.(*EqualPlan)
		if ok && fn.planAggregateEqual(pc, eq, dead) {
			fn.ensureExec()[pc-2].Op = opCompareCells
		}
	case OpGetField:
		if fn.planAggregateField(pc, dead) {
			fn.ensureExec()[pc-1].Op = opReadElementField
		}
	}
}

func (fn *Function) planAggregateEqual(pc int, eq *EqualPlan, dead func(Reg, int) bool) bool {
	if eq == nil || !eq.Kind.IsArray() || pc < 2 ||
		!validRegisterSet(fn.Size, eq.Left, eq.Right, eq.Dst) {
		return false
	}
	x, y := fn.Code[pc-2], fn.Code[pc-1]
	return x.Op == OpReadCell && y.Op == OpReadCell && validRegisterSet(fn.Size, x.A, x.D, y.A, y.D) &&
		x.D == eq.Left && y.D == eq.Right &&
		x.D != y.A && x.D != y.D && x.D != eq.Dst && y.D != eq.Dst &&
		dead(x.D, pc+1) && dead(y.D, pc+1)
}

func (fn *Function) planAggregateField(pc int, dead func(Reg, int) bool) bool {
	get := fn.Code[pc-1]
	return get.Op == seqBaseRecordSlice+seqGet &&
		validRegisterSet(fn.Size, get.A, get.B, get.D, fn.Code[pc].A, fn.Code[pc].D) &&
		get.D == fn.Code[pc].A && dead(get.D, pc+1)
}

// Size the initial stack and fold immediately invoked closures and methods.
// Keep the ordinary sequence available for observers and short budgets.
// Report whether these calls leave frame reuse possible.
func (fn *Function) planLocalOps() bool {
	tryReuse := true
	var protected *vm.RegisterSet
	fn.entryFrames = 1
	for pc, call := range fn.Code {
		switch call.Op {
		case OpCall:
			fn.entryFrames = max(fn.entryFrames, 2)
			if fn.ExecutionCode()[pc].Op == OpCall && fn.Module.code.Funcs[call.A].FastKind == fastHostMethod {
				fn.ensureExec()[pc].Op = OpHostMethod
			}
		case vm.Host:
			fn.planDirectHost(pc, call)
			fallthrough
		case OpIndirect, OpDefer, OpDeferIndirect, OpHostCallback, OpDirectCall, OpReflectCall:
			fn.entryFrames = initialFrameCapacity
			// Unknown call effects rule out reuse even on a dead path.
			// Check here before analyzing a potentially long prefix.
			if tryReuse && call.Op != vm.Host {
				_, tryReuse = fn.registerEffects(call, func(Reg) {})
			}
		case OpMapIter:
			fn.planMapRange(pc + 1)
		}
		if pc == 0 || call.Op != OpIndirect && call.Op != OpDeferIndirect {
			continue
		}
		if resolve := fn.Code[pc-1]; resolve.Op == OpResolveMethod && call.Op == OpIndirect {
			if fn.Size > vm.RegisterSetSize || resolve.D != call.A || resolve.A != call.B || resolve.D == resolve.A {
				continue
			}
			if protected == nil {
				protected = &vm.RegisterSet{}
				fn.protectStableSlots(protected)
			}
			if !protected.Has(call.B) && fn.DeadAfter(call.B, pc+1) {
				fn.ensureExec()[pc-1].Op = OpMethodCall
			}
			continue
		}
		// A range-over-function defer belongs to the iterator's caller.
		if call.Op == OpIndirect || fn.RangeCell == 0 {
			fn.planClosureCall(pc, call)
		}
	}
	return tryReuse
}

func (fn *Function) planClosureCall(pc int, call Instruction) {
	start, src := pc-1, call.A
	if m := fn.Code[start]; start > 0 && m.Op == vm.Move && m.D == src && m.B == 0 {
		start--
		src = m.A
	}
	makeClosure := fn.Code[start]
	if makeClosure.Op != OpClosure || makeClosure.D != src ||
		!fn.validCall(OpCall, int(call.D), int(makeClosure.A), int(call.B)) {
		return
	}
	// Neither copy may escape in the argument window or on any
	// successor of the call, including a back edge.
	callee := fn.Module.code.Funcs[makeClosure.A]
	live := func(r Reg) bool {
		return r >= call.B && int(r-call.B) < len(callee.Params) || !fn.DeadAfter(r, pc+1)
	}
	if live(src) || src != call.A && live(call.A) {
		return
	}
	fn.ensureExec()[start] = Instruction{Op: OpClosureCall, A: makeClosure.A, B: Reg(pc - start)}
}

// A prior address can observe writes to a register after its last direct
// read. Keep those slots and the stable inputs shared by frame plans.
func (fn *Function) protectStableSlots(protected *vm.RegisterSet) {
	for j := range fn.Params {
		protected.Add(Reg(j))
	}
	fn.protectFixedSlots(protected)
	for _, in := range fn.Code {
		if in.Op == OpLocalAddr {
			protected.Add(in.A)
		}
	}
}

func (fn *FunctionCode) protectFixedSlots(set *vm.RegisterSet) {
	for i := range fn.Literals {
		set.Add(fn.Literals[i].Index)
	}
	for _, capture := range fn.Captures {
		set.Add(capture.Dst)
	}
}

func (fn *Function) fastKind() uint8 {
	switch {
	case fn.Leaf != nil:
		return FastLeaf
	case fn.GuardExit != nil:
		return fastGuardExit
	case len(fn.scopeExits) != 0:
		return fastScope
	case fn.setter != nil:
		return fastSetter
	case fn.HostLeaf != nil:
		if fn.HostLeaf.path != nil {
			return fastHostMethod
		}
		return fastHostLeaf
	case fn.callbackHost().contextOnly():
		return fastContext
	case fn.scalarBlock():
		return fastBlock
	case fn.forwardsBlock():
		return fastForward
	}
	return FastNone
}

func (l *Literal) isInt() bool {
	return l.Val.Kind() == vm.IntKind && l.Val.X == nil
}

// Pool initialization tables across functions without changing the
// literal order used by word frames and bytecode serialization.
func splitLiterals(funcs []*Function) {
	var count, total int
	for _, fn := range funcs {
		start := total
		for j := range fn.Literals {
			if fn.Literals[j].isInt() {
				total++
			}
		}
		if total > start {
			count++
		}
	}
	if count == 0 {
		return
	}
	plans := make([]literalInit, count)
	ints := make([]intLiteral, total)
	for _, fn := range funcs {
		n, first, end := 0, len(fn.Literals), 0
		for j := range fn.Literals {
			l := &fn.Literals[j]
			if l.isInt() {
				ints[n] = intLiteral{index: l.Index, val: l.Val.I}
				n++
			} else {
				first = min(first, j)
				end = j + 1
			}
		}
		if n == 0 {
			continue
		}
		fn.initLits = &plans[0]
		plans = plans[1:]
		fn.initLits.ints = takeWindow(&ints, n)
		if end != 0 {
			fn.initLits.other = nonIntLiterals(fn.Literals[first:end:end], len(fn.Literals)-n)
		}
	}
}

// A single run can share the immutable source table. Copy only when
// integers separate non-integer literals, keeping their relative order.
func nonIntLiterals(lits []Literal, n int) []Literal {
	if len(lits) == n {
		return lits
	}
	other := make([]Literal, 0, n)
	for j := range lits {
		if !lits[j].isInt() {
			other = append(other, lits[j])
		}
	}
	return other
}

// Count direct recursion only if the entire body is read-only and
// contains no calls to other functions.
func (fn *Function) SelfCalls(receiver bool) int {
	n := 0
	if !plan.ReadOnly(fn.Code[:fn.BodyEnd], receiver, func(id Reg) bool {
		n++
		return id == fn.ID
	}) {
		return 0
	}
	return n
}

// A fused argument move may be omitted only when every path discards
// its destination before reading it. A partial write is not a kill.
func (fn *Function) DeadAfter(r Reg, start int) bool {
	used := false
	read := func(src Reg) { used = used || src == r }
	return vm.DeadAfter(len(fn.Code), start, func(pc int) (target int, stop, live bool) {
		in := fn.Code[pc]
		w, ok := fn.registerEffects(in, read)
		if !ok || used {
			return -1, true, true
		}
		if r >= w.First && int(r-w.First) < w.Full {
			return -1, true, false
		}
		return in.BranchTarget(pc), noFallthrough(in.Op), false
	})
}

// backwardLiveness answers questions in descending PC order. Stop the
// local scan at control flow and use the graph walk for unresolved uses.
func (fn *Function) backwardLiveness() func(Reg, int) bool {
	type access struct {
		pc   uint16 // one-based, zero means unseen
		read bool
	}
	var next []access
	cursor, end := len(fn.Code), len(fn.Code)
	remaining := fn.Size
	exit := true
	return func(r Reg, start int) bool {
		if next == nil {
			// Each graph walk tracks len(fn.Code) instructions. Delay the
			// table until the combined visited sets reach the frame size.
			if remaining > 0 {
				remaining -= len(fn.Code)
				return fn.DeadAfter(r, start)
			}
			next = make([]access, fn.Size)
		}
		for cursor > start {
			cursor--
			in := fn.Code[cursor]
			at := uint16(cursor + 1)
			w, ok := fn.registerEffects(in, func(src Reg) { next[src] = access{at, true} })
			if !ok || in.BranchTarget(cursor) >= 0 {
				end, exit = cursor, false
				continue
			}
			if noFallthrough(in.Op) {
				end, exit = cursor+1, true
			}
			// Reading and writing the same slot still needs its old value.
			for j := range w.Full {
				dst := int(w.First) + j
				if next[dst].pc != at {
					next[dst] = access{at, false}
				}
			}
		}
		if a := next[r]; a.pc != 0 && int(a.pc) <= end {
			return !a.read
		}
		return exit || fn.DeadAfter(r, end)
	}
}

// Reuse the literal window and clear only partial writes and registers
// that might be read before assignment on some path through the function.
func (fn *Function) planReusable(reuse *plan.ReuseAnalysis) {
	if fn.Size <= 0 || fn.Size > vm.RegisterSetSize || len(fn.Code) == 0 ||
		fn.Memo || fn.Variadic || fn.RangeCell != 0 || fn.MethodWrap || fn.HostWrap {
		return
	}
	// Reuse keeps literals and captured cells in place, and copies fresh
	// arguments before clearing locals. None of those slots may be reset.
	frame := plan.Window{Size: fn.Size, Params: len(fn.Params)}
	fn.protectFixedSlots(&frame.Fixed)
	fn.resetRegs, fn.Reusable = reuse.Analyze(frame, fn.Code,
		func(in Instruction) (vm.Writes, bool, bool) {
			w, ok := fn.registerEffects(in, reuse.Read)
			return w, noFallthrough(in.Op), ok
		})
}

// Use the original literals, independent of the storage chosen for execution.
func (fn *FunctionCode) literalSlot(index Reg) *Slot {
	for i := range fn.Literals {
		if fn.Literals[i].Index == index {
			return &fn.Literals[i].Val
		}
	}
	return nil
}

func (fn *FunctionCode) nilLiteral(index Reg) bool {
	v := fn.literalSlot(index)
	return v != nil && *v == (Slot{})
}

type FunctionPlan struct {
	Name        string
	Position    token.Position
	Frame       string
	SlotReason  string
	FastPath    string
	LeafReason  string
	EntryGuard  string
	Memoized    bool
	DirectHosts int
	HostChains  int
	HostMethods int `json:",omitempty"`
	GuardCalls  int

	ReflectedHosts int    `json:",omitempty"`
	ReflectedSites string `json:",omitempty"`
}

// ExplainPlan returns a detached snapshot in function order. Each entry
// includes the available name and source position. Methods and generated
// functions may share names. Observers, argument checks and budget limits
// can disable a shortcut at runtime. Reasons may change between versions.
func (p *Program) ExplainPlan() []FunctionPlan {
	plans := make([]FunctionPlan, len(p.code.Funcs))
	for i, fn := range p.code.Funcs {
		d := &plans[i]
		d.Name = fn.Qualified
		d.Position = p.code.Files.Position(fn.Entry)
		if fn.Scalar {
			d.Frame = "word"
			d.EntryGuard = fn.framePlan.EntryGuard()
		} else {
			d.Frame = "slot"
			d.SlotReason = fn.explainSlot()
		}
		d.Memoized = fn.Memo
		d.FastPath = [...]string{
			FastLeaf: "leaf", fastGuardExit: "guard", fastScope: "scope",
			fastHostLeaf: "host-leaf", fastHostMethod: "host-method", fastContext: "host-leaf", fastSetter: "setter",
			fastBlock: "closure", fastForward: "forward",
		}[fn.FastKind]
		if fn.FastKind == FastNone {
			switch {
			case p.code.Finalizers:
				d.LeafReason = "finalizers enabled"
			case p.code.Tracing:
				d.LeafReason = "tracing enabled"
			default:
				fn.planLeaf(&d.LeafReason)
			}
		}
		if len(fn.CallPlans) != 0 {
			d.ReflectedHosts, d.ReflectedSites = fn.reflectedHosts()
		}
		for _, in := range fn.Exec {
			switch in.Op {
			case OpDirectHost:
				d.DirectHosts++
			case OpHostChain:
				d.HostChains++
			case OpHostMethod:
				d.HostMethods++
			case OpGuardCall:
				d.GuardCalls++
			}
		}
	}
	return plans
}

// Look through execution rewrites to the binding at each original PC.
func (fn *Function) reflectedHosts() (int, string) {
	var sites strings.Builder
	count := 0
	for pc, in := range fn.Code {
		if in.Op != vm.Host || int(in.A) >= len(fn.CallPlans) {
			continue
		}
		call := &fn.CallPlans[in.A]
		if call.binding == nil || !call.binding.reflected {
			continue
		}
		if count > 0 {
			sites.WriteString(", ")
		}
		fmt.Fprintf(&sites, "pc %d (%s)", pc, call.Origin.Name)
		count++
	}
	return count, sites.String()
}

func (fn *Function) explainSlot() string {
	i := int(fn.framePlan.Index)
	switch fn.framePlan.Cause {
	case plan.SlotParameter:
		return fmt.Sprintf("parameter %d uses %s", i+1, fn.Params[i])
	case plan.SlotResult:
		return fmt.Sprintf("result %d uses %s", i+1, fn.Results[i])
	case plan.SlotHost:
		if i < len(fn.CallPlans) && fn.CallPlans[i].Origin.Name != "" {
			return "no word adapter for " + fn.CallPlans[i].Origin.Name
		}
		return fmt.Sprintf("no word adapter for host call %d", i)
	case plan.SlotCallee:
		return "calls " + fn.Module.code.Funcs[i].Qualified
	}
	return fn.framePlan.Reason(fn.Code)
}
