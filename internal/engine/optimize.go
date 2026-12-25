package engine

import (
	"fmt"
	"go/token"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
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
	callers := make(plan.Callers, len(p.code.Funcs))
	// Keep the propagation queue on the stack for small call graphs.
	mixed := make([]Reg, 0, 16)
	for _, fn := range p.code.Funcs {
		fn.framePlan = fn.scalarCode(callers)
		if fn.framePlan.Cause != 0 {
			mixed = append(mixed, fn.ID)
		}
	}
	callers.Propagate(mixed, func(id Reg) *plan.Frame { return &p.code.Funcs[id].framePlan })
	for _, fn := range p.code.Funcs {
		fn.Scalar = fn.framePlan.Cause == 0
		vm.PlanCopies(fn.Code)
		// Importing runtime enables tracing. Finalizer programs already
		// emit OpGC directly and retain their original scheduling path.
		if p.code.Tracing && !p.code.Finalizers {
			fn.planGC()
		}
		if fn.Memo {
			fn.installMemoOps()
		}
	}
}

// A caller may precede its callees. Resolve leaves before matching adapters,
// then choose all call targets before specializing any caller's instructions.
func (p *Program) planCalls() {
	funcs := p.code.Funcs
	hasGuards := false
	for _, fn := range funcs {
		fn.splitLiterals()
		fn.Leaf = fn.planLeaf(nil)
		fn.readReceiver = fn.Leaf == nil && fn.canReadReceiver()
		if fn.Scalar && fn.Leaf != nil {
			p.planWordLeaf(fn)
		}
		if fn.Leaf != nil && fn.Leaf.Guard != nil {
			hasGuards = true
		}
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
		fn.planDirectHosts()
		fn.planLocalOps()
		fn.planLocalStorage()
		fn.planAggregateReads()
		fn.planReusable(&reuse)
		fn.planComparisons()
	}
}

// Only omit snapshots whose sole consumer runs in the same batch. The
// remaining original instructions serve short budgets and branch entries.
func (fn *Function) planAggregateReads() {
	if fn.Scalar {
		return
	}
	for pc, in := range fn.Code {
		switch in.Op {
		case OpBuiltin:
			eq, ok := fn.Operations[in.A].plan.(*EqualPlan)
			if !ok || !eq.Kind.IsArray() || pc < 2 {
				continue
			}
			x, y := fn.Code[pc-2], fn.Code[pc-1]
			if x.Op == OpReadCell && y.Op == OpReadCell && x.D == eq.Left && y.D == eq.Right &&
				x.D != y.A && x.D != y.D && x.D != eq.Dst && y.D != eq.Dst &&
				fn.DeadAfter(x.D, pc+1) && fn.DeadAfter(y.D, pc+1) {
				fn.ensureExec()[pc-2].Op = opCompareCells
			}
		case OpGetField:
			if pc == 0 {
				continue
			}
			get := fn.Code[pc-1]
			if get.Op == seqBaseRecordSlice+seqGet && get.D == in.A && fn.DeadAfter(get.D, pc+1) {
				fn.ensureExec()[pc-1].Op = opReadElementField
			}
		}
	}
}

// Fold immediately invoked closures and methods.
// Keep the ordinary sequence available for observers and short budgets.
func (fn *Function) planLocalOps() {
	var protected *vm.RegisterSet
	for pc, call := range fn.Code {
		if call.Op == OpMapIter {
			if end := mapRangeEnd(fn.Code, pc+1); end != 0 {
				fn.ensureExec()[pc].B = end
			}
			continue
		}
		if call.Op != OpIndirect || pc == 0 {
			continue
		}
		if resolve := fn.Code[pc-1]; resolve.Op == OpResolveMethod {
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
		start, src := pc-1, call.A
		if m := fn.Code[start]; start > 0 && m.Op == vm.Move && m.D == src && m.B == 0 {
			start--
			src = m.A
		}
		makeClosure := fn.Code[start]
		if makeClosure.Op != OpClosure || makeClosure.D != src ||
			!fn.validCall(OpCall, int(call.D), int(makeClosure.A), int(call.B)) {
			continue
		}
		// Neither copy may escape in the argument window or on any
		// successor of the call, including a back edge.
		callee := fn.Module.code.Funcs[makeClosure.A]
		live := func(r Reg) bool {
			return r >= call.B && int(r-call.B) < len(callee.Params) || !fn.DeadAfter(r, pc+1)
		}
		if live(src) || src != call.A && live(call.A) {
			continue
		}
		fn.ensureExec()[start] = Instruction{Op: OpClosureCall, A: makeClosure.A, B: Reg(pc - start)}
	}
}

// A prior address can observe writes to a register after its last direct
// read. Keep those slots and the stable inputs shared by frame plans.
func (fn *Function) protectStableSlots(protected *vm.RegisterSet) {
	for j := range fn.Params {
		protected.Add(Reg(j))
	}
	for _, lit := range fn.Literals {
		protected.Add(lit.Index)
	}
	for _, capture := range fn.Captures {
		protected.Add(capture.Dst)
	}
	for _, in := range fn.Code {
		if in.Op == OpLocalAddr {
			protected.Add(in.A)
		}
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
		return fastHostLeaf
	}
	return FastNone
}

func (l *Literal) isInt() bool {
	return l.Val.Kind == vm.IntKind && l.Val.X == nil && l.Val.Text == "" && l.Val.F == 0 && !l.Val.B
}

func (fn *Function) splitLiterals() {
	intCount := 0
	for i := range fn.Literals {
		if fn.Literals[i].isInt() {
			intCount++
		}
	}
	if intCount == 0 {
		return
	}
	fn.intLits = make([]intLiteral, 0, intCount)
	fn.otherLits = make([]Literal, 0, len(fn.Literals)-intCount)
	for i := range fn.Literals {
		l := &fn.Literals[i]
		if l.isInt() {
			fn.intLits = append(fn.intLits, intLiteral{index: l.Index, val: l.Val.I})
		} else {
			fn.otherLits = append(fn.otherLits, *l)
		}
	}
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
	for _, l := range fn.Literals {
		frame.Fixed.Add(l.Index)
	}
	for _, c := range fn.Captures {
		frame.Fixed.Add(c.Dst)
	}
	fn.resetRegs, fn.Reusable = reuse.Analyze(frame, fn.Code,
		func(in Instruction) (vm.Writes, bool, bool) {
			w, ok := fn.registerEffects(in, func(Reg) {})
			return w, noFallthrough(in.Op), ok
		},
		func(in Instruction, assigned vm.RegisterSet) (missing vm.RegisterSet) {
			fn.registerEffects(in, func(src Reg) {
				if !assigned.Has(src) {
					missing.Add(src)
				}
			})
			return
		})
}

// A shortcut must fit the budget and the entire stack it replaces.
// A plan that touches registers needs an allocated window. A skipped
// call with no writes needs only the logical space below maxSlots.
type callBounds struct {
	cost, size, frames int
}

func (b callBounds) fits(left, room, depth int) bool {
	return b.cost <= left && b.size <= room && depth+b.frames <= MaxCallFrames
}

// A leaf runs in the next register window without pushing a frame.
// Keep original code for observation, stack faults and budget boundaries.
type leafPlan struct {
	plan.Leaf
	Guard *DynamicType // read one field of a matching boxed record
}

func (fn *Function) smallCall() bool { return fn.smallCallBlocker() == "" }

func (fn *Function) smallCallBlocker() string {
	n := int(fn.BodyEnd)
	switch {
	case n > 2*plan.LeafLimit || n > len(fn.Code):
		return "body exceeds instruction limit"
	case fn.Size > plan.LeafSlots:
		return "frame exceeds register limit"
	case fn.Memo:
		return "memoization enabled"
	case fn.MethodWrap || fn.HostWrap:
		return "wrapper function"
	case fn.Variadic:
		return "variadic arguments"
	case fn.RangeCell != 0:
		return "range loop state"
	case len(fn.Captures) > 0:
		return "closure captures"
	case len(fn.Results) > 1:
		return "multiple results"
	}
	return ""
}

func (k Kind) leafScalar() bool { return k.wordKind() || k == Text }

func (fn *Function) planLeaf(reason *string) *leafPlan {
	skip := func(message string, value ...int) *leafPlan {
		if reason != nil {
			if len(value) != 0 {
				message = fmt.Sprintf(message, value[0])
			}
			*reason = message
		}
		return nil
	}
	n := int(fn.BodyEnd)
	if blocker := fn.smallCallBlocker(); blocker != "" {
		return skip(blocker)
	}
	if n == 0 || len(fn.Results) == 0 {
		return skip("requires a return value")
	}
	if n == 2 && len(fn.Params) == 1 && fn.Params[0] == PointerKind && fn.Results[0].wordKind() {
		read, ret := fn.Code[0], fn.Code[1]
		if read.Op == OpReadRef && read.A == 0 && ret.Op == OpReturn && ret.D == read.D {
			return &leafPlan{Leaf: plan.Leaf{Result: read.B, Deref: true}}
		}
	}
	if fn.Results[0] == AnyKind {
		if leaf := fn.planGuardedField(); leaf != nil {
			return leaf
		}
		return skip("no guarded field projection")
	}
	if !fn.Results[0].leafScalar() {
		if reason != nil {
			*reason = "unsupported result type " + fn.Results[0].String()
		}
		return nil
	}
	var inputs plan.Inputs
	for j, k := range fn.Params {
		if !k.leafScalar() && k != Structure {
			return skip("unsupported parameter %d", j+1)
		}
		inputs.Define(Reg(j), k == Structure)
	}
	for _, l := range fn.Literals {
		if l.Val.X != nil {
			return skip("boxed literal in r%d", int(l.Index))
		}
		inputs.Define(l.Index, false)
	}
	body, ok := inputs.Match(fn.Code[:n], reason)
	if !ok {
		return nil
	}
	body.Borrow = len(fn.Params) == 1 && fn.Params[0] == Structure
	return &leafPlan{Leaf: body}
}

// Costs include the selected return but exclude the caller's opCall.
const (
	projectionHit  = 6
	projectionMiss = 5
)

// Match a comma-ok assertion whose result is only read on success:
// if v, ok := x.(T); ok { return v.Field }; return x
// The interface owns a snapshot of T. Reading a field cannot mutate it,
// and the failure path never observes the zero value of T. Older images
// copy the assertion result where current compilers transfer it.
func (fn *Function) planGuardedField() *leafPlan {
	if fn.BodyEnd != 7 || len(fn.Params) != 1 || fn.Params[0] != AnyKind || len(fn.Literals) != 1 {
		return nil
	}
	site := fn.Literals[0]
	t, ok := site.Val.X.(*DynamicType)
	if !ok || t.Kind != Structure || t.Shape == nil || site.Index == 0 {
		return nil
	}
	c := fn.Code
	test, value, flag, branch, field := c[0], c[1], c[2], c[3], c[4]
	if test.Op != OpAssertOK || test.A != 0 || test.B != site.Index || test.D == 0 ||
		(value.Op != OpCopyRecord && value.Op != vm.Move) || value.A != test.D || value.D == 0 || value.D == test.D+1 ||
		flag.Op != vm.CopyBool || flag.A != test.D+1 || flag.D == 0 || flag.D == value.D ||
		branch.Op != vm.False || branch.A != flag.D || branch.D != 6 ||
		field.Op != OpGetField || field.A != value.D || int(field.B) >= len(t.Shape.Zero) ||
		c[5].Op != OpReturn || c[5].D != field.D || c[6].Op != OpReturn || c[6].D != 0 {
		return nil
	}
	return &leafPlan{Guard: t, Leaf: plan.Leaf{Result: field.B}}
}

func (p *leafPlan) guardedField(i *Instance, x Slot, left *int) Slot {
	// Charge exactly the original instructions through the selected return.
	if v, ok := i.matchRecord(x.X, p.Guard); ok {
		*left -= projectionHit
		return storage.Read(v.value.X.(Fields)[p.Result])
	}
	*left -= projectionMiss
	return x
}

func (f *Func) allowLeaf(fn *Function, left int) bool {
	if int(fn.BodyEnd) > left || len(f.state.Frames) >= MaxCallFrames {
		return false
	}
	return f.canElideCalls() || f.unobserved(fn)
}

// A small method with branches can use the VM directly. Unlike a
// straight-line leaf its cost depends on which return it reaches.
func (fn *Function) canReadReceiver() bool {
	if len(fn.Params) == 0 || fn.Params[0] != Structure || !fn.smallCall() || len(fn.Results) != 1 ||
		!fn.Results[0].leafScalar() {
		return false
	}
	for _, k := range fn.Params[1:] {
		if !k.leafScalar() {
			return false
		}
	}
	for _, l := range fn.Literals {
		if l.Val.X != nil || l.Index == 0 {
			return false
		}
	}
	return plan.ReadReceiver(fn.Code[:fn.BodyEnd])
}

// Keep two recent targets per dispatch batch so alternating concrete
// receivers do not require a method table lookup on every call.
type methodLookup [2]struct {
	typ    *DynamicType
	key    MethodKey
	target *Closure
}

func (m *methodLookup) lookup(typ *DynamicType, key MethodKey) *Closure {
	for j := range m {
		if m[j].typ == typ && m[j].key == key {
			return m[j].target
		}
	}
	m[1] = m[0]
	m[0].typ, m[0].key, m[0].target = typ, key, nil
	target := typ.Methods[key].Body
	if target == nil || len(target.cells) != 0 {
		return nil
	}
	fn := target.Fn
	if len(fn.Params) == 0 || fn.Params[0] != typ.Kind {
		return nil
	}
	// Only scalar and text projections may leave the borrowed frame.
	if p := fn.Leaf; !fn.readReceiver && (p == nil || p.Guard != nil || p.Deref || typ.Kind == Structure && p.Result == 0) {
		return nil
	}
	m[0].target = target
	return target
}

// The caller has charged resolution. Borrow only for the complete
// unobserved call, including the indirect call instruction and return.
func (m *methodLookup) run(f *Func, in, call Instruction, r []Slot, base, left int) int {
	v, _ := r[in.A].X.(*scriptBox)
	if left < 2 || v == nil || v.owner != f.state.Instance {
		return 0
	}
	site := r[in.B].X.(MethodSite)
	if site.Direct {
		return 0
	}
	target := m.lookup(v.currentType(), site.Key)
	if target == nil {
		return 0
	}
	callee := target.Fn
	recv := int(in.A)
	end := recv + len(callee.Params)
	if end > len(r) || int(call.D) >= len(r) || int(in.D) >= recv && int(in.D) < end ||
		base+callee.Size > len(f.state.Regs) || !f.allowLeaf(callee, left-1) {
		return 0
	}
	f.flushTopCache()
	child := f.state.Regs[base : base+callee.Size]
	copyRegisters(child[1:], r[recv+1:end])
	var result Slot
	cost := int(callee.BodyEnd)
	if callee.readReceiver {
		result, cost = callee.evalReceiver(child, v.value.X.(Fields))
		clear(child)
		if cost == 0 {
			return 0
		}
	} else {
		child[0] = v.value
		result = callee.Leaf.eval(callee, child)
	}
	// Publish only after every field on the selected path proved safe.
	r[in.D], r[recv] = Slot{X: target}, Slot{}
	r[call.D] = result
	return cost + 1
}

// Keep the record outside the register file. If a field could carry a
// nested record or a live view, retry with the ordinary receiver copy.
func (fn *Function) evalReceiver(r []Slot, fields Fields) (Slot, int) {
	for _, l := range fn.Literals {
		r[l.Index] = l.Val
	}
	code := fn.Code[:fn.BodyEnd]
	left := len(code)
	for pc := 0; ; pc++ {
		if code[pc].Op < vm.Extension {
			pc = vm.RunValues(code, r, pc, &left, nil, nil, nil, nil)
		}
		in := code[pc]
		left--
		if in.Op == OpReturn {
			return r[in.D], len(code) - left
		}
		if int(in.B) >= len(fields) || fields[in.B].X != nil {
			return Slot{}, 0
		}
		r[in.D] = fields[in.B]
	}
}

// Only the arithmetic remains after loading the fields of read-only
// value parameters. Both layouts use the ordinary VM for those operations.
func (p *leafPlan) run(fn *Function, r, args []Slot) Slot {
	copyRegisters(r, args)
	return p.eval(fn, r)
}

func (p *leafPlan) eval(fn *Function, r []Slot) Slot {
	for _, l := range fn.Literals {
		r[l.Index] = l.Val
	}
	for _, load := range p.Fields {
		r[load.D] = storage.Read(r[load.A].X.(Fields)[load.B])
	}
	if n := len(p.Ops); n != 0 {
		vm.RunValues(p.Ops, r, 0, &n, nil, nil, nil, nil)
	}
	v := r[p.Result]
	clear(r)
	return v
}

// Leaf plans contain only scalar arithmetic, so execute them directly.
// The caller charges BodyEnd once and has already checked the budget.
func (p *leafPlan) runWords(r []vm.Word) vm.Word {
	for _, in := range p.Ops {
		d, a, b := in.D, in.A, in.B
		switch in.Op {
		case vm.IAddImm:
			r[d] = vm.IntWord(r[a].Int() + vm.Immediate(b))
		case vm.IAdd:
			r[d] = vm.IntWord(r[a].Int() + r[b].Int())
		case vm.ISub:
			r[d] = vm.IntWord(r[a].Int() - r[b].Int())
		case vm.IMul:
			r[d] = vm.IntWord(r[a].Int() * r[b].Int())
		case vm.And:
			r[d] = vm.IntWord(r[a].Int() & r[b].Int())
		case vm.Or:
			r[d] = vm.IntWord(r[a].Int() | r[b].Int())
		case vm.Xor:
			r[d] = vm.IntWord(r[a].Int() ^ r[b].Int())
		case vm.AndNot:
			r[d] = vm.IntWord(r[a].Int() &^ r[b].Int())
		case vm.FAdd:
			r[d] = vm.FloatWord(r[a].Float() + r[b].Float())
		case vm.FSub:
			r[d] = vm.FloatWord(r[a].Float() - r[b].Float())
		case vm.FMul:
			r[d] = vm.FloatWord(r[a].Float() * r[b].Float())
		case vm.FDiv:
			r[d] = vm.FloatWord(r[a].Float() / r[b].Float())
		case vm.IMin:
			r[d] = vm.IntWord(min(r[a].Int(), r[b].Int()))
		case vm.IMax:
			r[d] = vm.IntWord(max(r[a].Int(), r[b].Int()))
		case vm.UMin:
			r[d] = vm.IntWord(int(min(uint(r[a].Int()), uint(r[b].Int()))))
		case vm.UMax:
			r[d] = vm.IntWord(int(max(uint(r[a].Int()), uint(r[b].Int()))))
		case vm.FMin:
			r[d] = vm.FloatWord(min(r[a].Float(), r[b].Float()))
		case vm.FMax:
			r[d] = vm.FloatWord(max(r[a].Float(), r[b].Float()))
		case vm.IEq:
			r[d] = vm.BoolWord(r[a].Int() == r[b].Int())
		case vm.INe:
			r[d] = vm.BoolWord(r[a].Int() != r[b].Int())
		case vm.ILt:
			r[d] = vm.BoolWord(r[a].Int() < r[b].Int())
		case vm.ILe:
			r[d] = vm.BoolWord(r[a].Int() <= r[b].Int())
		case vm.IGt:
			r[d] = vm.BoolWord(r[a].Int() > r[b].Int())
		case vm.IGe:
			r[d] = vm.BoolWord(r[a].Int() >= r[b].Int())
		case vm.FEq:
			r[d] = vm.BoolWord(r[a].Float() == r[b].Float())
		case vm.FNe:
			r[d] = vm.BoolWord(r[a].Float() != r[b].Float())
		case vm.FLt:
			r[d] = vm.BoolWord(r[a].Float() < r[b].Float())
		case vm.FLe:
			r[d] = vm.BoolWord(r[a].Float() <= r[b].Float())
		case vm.FGt:
			r[d] = vm.BoolWord(r[a].Float() > r[b].Float())
		case vm.FGe:
			r[d] = vm.BoolWord(r[a].Float() >= r[b].Float())
		case vm.BEq:
			r[d] = vm.BoolWord(r[a].Bool() == r[b].Bool())
		case vm.BNe:
			r[d] = vm.BoolWord(r[a].Bool() != r[b].Bool())
		default:
			panic("invalid leaf operation")
		}
	}
	return r[p.Result]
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

// A conditional return can be cheaper than setting up the frame for the
// unused body. Only speculate on ordinary fields and pure pointer getters.
// A miss executes the original call, including all nil checks and observers.
type returnGuard struct {
	getter        *Function
	scope         *exitPlan
	parent, field Reg
	when          bool
	callBounds
}

func (fn *Function) planReturnGuard() *returnGuard {
	if len(fn.Results) != 0 || len(fn.Params) == 0 || fn.Params[0] != PointerKind ||
		fn.Memo || fn.MethodWrap || fn.HostWrap || len(fn.Captures) != 0 || fn.RangeCell != 0 {
		return nil
	}
	code := fn.Code
	if len(code) < 3 {
		return nil
	}
	if code[0].Op == OpBox {
		return fn.scopedGuard()
	}
	g := returnGuard{callBounds: callBounds{size: fn.Size, frames: 1}}
	// For a non-nil receiver a leading nil test must fall through.
	pc := 0
	if test := code[0]; test.Op == OpPointerEqual && test.A == 0 && code[1].Op == vm.True && code[1].A == test.D {
		if !fn.nilLiteral(test.B) {
			return nil
		}
		pc = 2
	}
	var receiver Reg
	if in := code[pc]; in.Op == OpFieldAddr && in.A == 0 {
		receiver, g.parent = in.D, in.B
		pc++
	}
	if pc+1 >= len(code) {
		return nil
	}
	read, branch := code[pc], code[pc+1]
	switch read.Op {
	case OpReadRef:
		if read.A != receiver {
			return nil
		}
		g.field = read.B
	case OpCall:
		child := fn.Module.code.Funcs[read.A]
		if read.B != receiver || child.Leaf == nil || !child.Leaf.Deref || child.Results[0] != Boolean {
			return nil
		}
		g.getter, g.field = child, child.Leaf.Result
		g.frames = 2
		g.cost += int(child.BodyEnd)
		g.size += child.Size
	default:
		return nil
	}
	if (branch.Op != vm.True && branch.Op != vm.False) || branch.A != read.D {
		return nil
	}
	g.when = branch.Op == vm.True
	if code[branch.D].Op != OpReturn {
		if pc+2 >= len(code) || code[pc+2].Op != OpReturn {
			return nil
		}
		g.when = !g.when
	}
	g.cost += pc + 3
	return &g
}

func (g *returnGuard) canSkip(f *Func, fn *Function, base, left int, arg *Slot) bool {
	return g.fits(left, MaxSlots-base, len(f.state.Frames)) &&
		(f.canElideCalls() || g.unobserved(f, fn)) && g.matches(arg)
}

func (g *returnGuard) unobserved(f *Func, fn *Function) bool {
	if g.scope != nil {
		return !f.state.Instance.hooks.watches(fn) && g.scope.unobserved(f)
	}
	return f.unobserved(fn, g.getter)
}

func (g *returnGuard) matches(arg *Slot) bool {
	if g.scope != nil {
		return g.scope.matches(arg)
	}
	if v := storage.ScriptCell(arg, g.parent); v != nil {
		if g.field != 0 {
			rec, _ := v.X.(Fields)
			if rec == nil {
				return false
			}
			v = &rec[g.field-1]
		}
		return v.Kind != storage.ViewKind && v.B == g.when
	}
	return false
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
	GuardCalls  int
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
			fastHostLeaf: "host-leaf", fastSetter: "setter",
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
		for _, in := range fn.Exec {
			switch in.Op {
			case OpDirectHost:
				d.DirectHosts++
			case OpHostChain:
				d.HostChains++
			case OpGuardCall:
				d.GuardCalls++
			}
		}
	}
	return plans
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
