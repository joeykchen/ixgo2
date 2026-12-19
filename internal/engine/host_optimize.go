package engine

import "github.com/goplus/ixgo2/internal/vm"

const (
	adapterGeneric uint8 = iota
	adapterPair
	adapterVoid
	tripleDirect
	tripleRead0
	tripleRead01
)

const wrappedSentinel = Reg(0xffff)

// A static adapter can read arguments directly from its caller, including
// through one forwarding function. Keep the original host register numbers:
// CallFrame.Site exposes them and two arguments need not be adjacent.
type hostLeaf struct {
	pair            directPair
	Bound           *hostBinding
	mode            uint8
	target          *Function // nil for an empty procedure
	guardFn         *Function // optional guarded-field helper invoked on an argument
	args            []hostOperand
	result          Reg
	forward, hostPC int         // PCs after the optional forwarding call and the host call
	projectCost     int         // instructions in proven field projections before the host call
	guardCount      int         // runtime guarded-field projections in args
	store           hostOperand // optional opWriteRef store-back of host result (store.pc != 0)
	callBounds
}

// Only these operand fields are used on a two-argument call. Keep them
// together with the adapter so the VM need not walk the full argument plan.
type directPair struct {
	call            func(dst, x, y *Slot)
	x, y, field, pc Reg
}

func newHostLeaf(fn *Function, cost int) hostLeaf {
	return hostLeaf{target: fn, callBounds: callBounds{cost: cost, size: fn.Size, frames: 1}}
}

func (p *hostLeaf) finalizeFast() {
	p.mode = adapterGeneric
	if p.Bound == nil || p.store.pc != 0 {
		return
	}
	for _, arg := range p.args {
		if arg.guard != nil || arg.unboxField != 0 {
			return
		}
	}
	switch a := p.args; len(a) {
	case 0:
		if p.Bound.voidFn != nil && len(p.target.Results) == 0 {
			p.mode = adapterVoid
		}
	case 2:
		if p.Bound.Pair == nil || a[1].pc != 0 {
			return
		}
		p.pair = directPair{p.Bound.Pair, a[0].src, a[1].src, a[0].field, a[0].pc}
		p.mode = adapterPair
	case 3:
		if p.Bound.Triple == nil || a[2].pc != 0 {
			return
		}
		switch {
		case a[0].pc != 0 && a[1].pc != 0:
			p.mode = tripleRead01
		case a[0].pc != 0:
			p.mode = tripleRead0
		case a[1].pc == 0:
			p.mode = tripleDirect
		}
	}
}

type hostOperand struct {
	src, dst   Reg
	field, pc  Reg          // nonzero PC after a pointer read (or store-back), for fault attribution
	guard      *DynamicType // optional runtime guarded-field projection
	guardField Reg
	unboxField Reg // one-based field index for a statically proven record unbox
}

// Sources are one-based until binding. Zero marks an unavailable value.
type hostInputs [leafSlots]hostOperand

func (a hostOperand) directInput() bool {
	return a.src != 0 && a.pc == 0 && a.guard == nil && a.unboxField == 0
}

func (fn *FunctionCode) hostParams(base Reg) (args hostInputs) {
	for j := range fn.Params {
		args[j].src = base + Reg(j) + 1
	}
	return
}

// Include the implicit return of a procedure with no explicit return.
func (fn *Function) adapterBody() []Instruction {
	if !fn.smallCall() || len(fn.Literals) != 0 {
		return nil
	}
	return fn.bodyWithReturn()
}

func (fn *FunctionCode) bodyWithReturn() []Instruction {
	n := int(fn.BodyEnd)
	if n == 0 || fn.Code[n-1].Op != OpReturn {
		n++
	}
	if n > len(fn.Code) || fn.Code[n-1].Op != OpReturn {
		return nil
	}
	return fn.Code[:n]
}

func (fn *Function) planHostLeaf() *hostLeaf {
	if fn.HostWrap {
		if len(fn.Params) != 0 || len(fn.Results) != 0 || fn.Variadic || len(fn.Literals) != 0 ||
			len(fn.Captures) != 0 || len(fn.Code) < 2 || fn.BodyEnd > 2 || fn.Code[1].Op != OpReturn {
			return nil
		}
		p := newHostLeaf(fn, 2)
		if !p.bindAdapter(0, 0, 0) {
			return nil
		}
		p.finalizeFast()
		if p.mode != adapterVoid {
			return nil
		}
		return &p
	}
	body := fn.adapterBody()
	if len(body) == 1 && len(fn.Results) == 0 {
		return &hostLeaf{callBounds: callBounds{cost: 1, size: fn.Size, frames: 1}}
	}
	if len(body) < 2 {
		return nil
	}
	inputs := fn.hostParams(0)
	p := newHostLeaf(fn, len(body))
	if call := body[len(body)-2]; call.Op == OpCall {
		target := fn.Module.code.Funcs[call.A]
		if len(target.Results) != len(fn.Results) || len(fn.Results) == 1 && body[len(body)-1].D != call.D {
			return nil
		}
		for _, in := range body[:len(body)-2] {
			if in.Op > vm.CopyBool {
				return nil
			}
			inputs[in.D] = inputs[in.A]
		}
		p.forward = len(body) - 1
		body = target.adapterBody()
		if len(body) < 2 {
			return nil
		}
		copy(inputs[:len(target.Params)], inputs[call.B:])
		clear(inputs[len(target.Params):])
		p.target = target
		p.size += target.Size
		p.frames++
		p.cost += len(body)
	}
	if !p.bindReturn(body) || !p.mapArguments(&inputs, 0, nil) {
		return nil
	}
	p.finalizeFast()
	return &p
}

func (p *hostLeaf) bindReturn(body []Instruction) bool {
	n := len(body)
	if n >= 3 && len(p.target.Results) == 0 && body[n-2].Op == OpWriteRef {
		p.store.pc = Reg(n - 1)
		return p.bindAdapter(n-3, body[n-2].B, 1)
	}
	return p.bindAdapter(n-2, body[n-1].D, len(p.target.Results))
}

func (p *hostLeaf) bindAdapter(pc int, dst Reg, wantOut int) bool {
	host := p.target.Code[pc]
	if host.Op != vm.Host || host.A != 0 || len(p.target.Calls) != 1 || len(p.target.CallPlans) != 1 ||
		wantOut != 0 && host.D != dst {
		return false
	}
	plan := p.target.CallPlans[0]
	if plan.Origin.Signature == "" || plan.Origin.Private || plan.Table || plan.Boxed != nil ||
		plan.Out != wantOut || plan.In > leafSlots {
		return false
	}
	p.hostPC, p.result = pc+1, host.D
	// The binding can serve multiple call sites. Keep this register window
	// on a private copy so the leaf can invoke the host directly.
	if p.Bound = plan.binding; p.Bound != nil && p.Bound.invoke != nil {
		b := *plan.binding
		b.Site = b.Site.at(host.D, plan.X, plan.Y)
		p.Bound = &b
	}
	return true
}

func (p *hostLeaf) mapArguments(inputs *hostInputs, start int, project func(Instruction) (Reg, bool)) bool {
	plan := p.target.CallPlans[0]
	// A read may fault. Never remove, duplicate or reorder one.
	reads := 0
	guards := 0
	for pc := start; pc < p.hostPC-1; pc++ {
		in := p.target.Code[pc]
		if project != nil && int(in.D) < len(p.target.Params) {
			return false
		}
		switch {
		case in.Op <= vm.CopyBool:
			inputs[in.D] = inputs[in.A]
		case (in.Op == OpCall || in.Op == OpGetField) && project != nil:
			src, ok := project(in)
			if !ok {
				return false
			}
			inputs[in.D] = hostOperand{src: src + 1}
		case in.Op == OpCall && project == nil:
			g := p.target.Module.code.Funcs[in.A]
			if g.Leaf == nil || g.Leaf.Guard == nil || len(g.Params) != 1 ||
				p.guardFn != nil && p.guardFn != g {
				return false
			}
			src := inputs[in.B]
			if !src.directInput() {
				return false
			}
			p.guardFn = g
			inputs[in.D] = hostOperand{src: src.src, guard: g.Leaf.Guard, guardField: g.Leaf.Result}
			guards++
		case in.Op == OpReadRef && inputs[in.A].pc == 0 && inputs[in.A].unboxField == 0 && p.projectCost == 0 && guards == 0:
			inputs[in.D] = hostOperand{src: inputs[in.A].src, field: in.B, pc: Reg(pc + 1)}
			reads++
		default:
			return false
		}
	}
	p.args = make([]hostOperand, plan.In)
	var last Reg
	usedGuards := 0
	for j := range p.args {
		dst := plan.X + Reg(j)
		if plan.In == 2 && j == 1 {
			dst = plan.Y
		}
		x := inputs[dst]
		if x.src == 0 || x.unboxField == wrappedSentinel {
			return false
		}
		if x.pc != 0 {
			if x.pc <= last {
				return false
			}
			last = x.pc
			reads--
		}
		if x.guard != nil {
			usedGuards++
		}
		x.src--
		x.dst = dst
		p.args[j] = x
	}
	if reads != 0 || usedGuards != guards {
		return false
	}
	if p.store.pc != 0 {
		wr := p.target.Code[p.store.pc-1]
		dst := inputs[wr.D]
		if !dst.directInput() {
			return false
		}
		p.store.src, p.store.field = dst.src-1, wr.A
	}
	// Both standalone adapters and record producers can project arguments.
	// Sequential projections reuse one frame but each consumes its own budget.
	if guards > 0 {
		p.guardCount = guards
		p.cost += guards * projectionHit
		p.size += p.guardFn.Size
		p.frames++
	}
	return true
}

// A pointer field setter of the form: [if p != nil {] p.Field = guard(x) [}]
type fieldSetter struct {
	target     *Function
	guardFn    *Function
	guard      *DynamicType
	guardField Reg
	writeField Reg
	costNil    int
	callBounds
}

func (fn *Function) planFieldSetter() *fieldSetter {
	if !fn.smallCall() || len(fn.Results) != 0 || len(fn.Params) != 2 ||
		fn.Params[0] != PointerKind || fn.Params[1] != AnyKind {
		return nil
	}
	body := fn.bodyWithReturn()
	n := len(body)
	if n < 3 {
		return nil
	}
	s := fieldSetter{target: fn}
	pc := 0
	if len(body) >= 4 && body[0].Op == OpPointerEqual && body[0].A == 0 {
		if !fn.nilLiteral(body[0].B) {
			return nil
		}
		switch {
		case body[1].Op == vm.True && body[1].A == body[0].D && int(body[1].D) == n-1:
			s.costNil = 3 // opPointerEqual + vm.True + opReturn
			pc = 2
		case len(body) >= 5 && body[1].Op == vm.Not && body[1].A == body[0].D &&
			body[2].Op == vm.False && body[2].A == body[1].D && int(body[2].D) == n-1:
			s.costNil = 4 // opPointerEqual + vm.Not + vm.False + opReturn
			pc = 3
		default:
			return nil
		}
	} else if len(fn.Literals) != 0 {
		return nil
	}
	if pc+2 > n-1 {
		return nil
	}
	argReg := Reg(1)
	for pc < n-3 && body[pc].Op <= vm.CopyBool {
		if body[pc].A == argReg {
			argReg = body[pc].D
		} else {
			return nil
		}
		pc++
	}
	call, wr := body[pc], body[pc+1]
	if pc+2 != n-1 || call.Op != OpCall || call.B != argReg || wr.Op != OpWriteRef || wr.D != 0 || wr.B != call.D {
		return nil
	}
	g := fn.Module.code.Funcs[call.A]
	if g.Leaf == nil || g.Leaf.Guard == nil || len(g.Params) != 1 {
		return nil
	}
	s.guardFn = g
	s.guard = g.Leaf.Guard
	s.guardField = g.Leaf.Result
	s.writeField = wr.A
	s.callBounds = callBounds{size: fn.Size + g.Size, cost: n + projectionHit, frames: 2}
	return &s
}

type guardCall struct {
	callee *Function
	guard  *returnGuard
	recv   Reg
	moves  int
	next   int
}

// A fresh one-field record passed straight into an adapter need never be
// allocated if the adapter only observes that field. Both hosts still run
// at their original sites, in order. Keep the bytecode for stepping and faults.
// When first is nil, the chain bypasses an opInterfaceBox directly into last.
type hostChain struct {
	first      *hostLeaf
	last       hostLeaf
	setter     *fieldSetter
	setterRecv Reg
	setterVal  Reg
	guard      *Function
	lastDst    Reg
	next       int
	callBounds
}

// Derive plans after linking. A caller may precede any of its callees.
func (p *Program) planCalls() {
	var producers []*hostLeaf
	hasGuards := false
	hasGuardExits := false
	for _, fn := range p.code.Funcs {
		fn.splitLiterals()
		fn.Leaf = fn.planLeaf(nil)
		if fn.Leaf != nil && fn.Leaf.Guard != nil {
			hasGuards = true
		}
	}
	for _, fn := range p.code.Funcs {
		fn.HostLeaf = fn.planHostLeaf()
		fn.setter = fn.planFieldSetter()
		fn.GuardExit = fn.planReturnGuard()
		switch {
		case fn.Leaf != nil:
			fn.FastKind = FastLeaf
		case fn.GuardExit != nil:
			fn.FastKind = fastGuardExit
			hasGuardExits = true
		case len(fn.scopeExits) != 0:
			fn.FastKind = fastScope
		case fn.setter != nil:
			fn.FastKind = fastSetter
		case fn.HostLeaf != nil:
			fn.FastKind = fastHostLeaf
		default:
			fn.FastKind = FastNone
		}
		if producer := fn.recordAdapter(); producer != nil {
			producer.finalizeFast()
			if producers == nil {
				producers = make([]*hostLeaf, len(p.code.Funcs))
			}
			producers[fn.ID] = producer
		}
	}
	for _, fn := range p.code.Funcs {
		// Programs without record adapters, guards, or guard exits need no second bytecode scan.
		if !fn.Memo && (producers != nil || hasGuards || hasGuardExits) {
			fn.planHostChains(producers, hasGuardExits)
		}
		fn.planDirectHosts()
		fn.planReusable()
	}
}

// Pre-bind vm.Host calls backed by HostSpec so executeBatch invokes HostInvoker
// directly without going through a per-binding closure wrapper.
func (fn *Function) planDirectHosts() {
	if len(fn.CallPlans) == 0 {
		return
	}
	var hostCalls []boundHostCall
	for pc, in := range fn.Code {
		if in.Op != vm.Host {
			continue
		}
		if fn.Exec != nil && fn.Exec[pc].Op != vm.Host {
			continue
		}
		idx := int(in.A)
		if idx >= len(fn.CallPlans) {
			continue
		}
		plan := fn.CallPlans[idx]
		if plan.binding == nil || plan.binding.invoke == nil || plan.Table || plan.Boxed != nil {
			continue
		}
		if hostCalls == nil {
			hostCalls = make([]boundHostCall, len(fn.CallPlans))
		}
		site := plan.binding.Site.at(in.D, plan.X, plan.Y)
		if hostCalls[idx].invoke != nil && hostCalls[idx].site != site {
			continue
		}
		hostCalls[idx] = boundHostCall{
			invoke: plan.binding.invoke,
			site:   site,
			layout: plan.binding.layout,
		}
		fn.ensureExec()[pc] = Instruction{Op: OpDirectHost, D: in.D, A: in.A}
	}
	if hostCalls != nil {
		fn.hostCalls = hostCalls
	}
}

func (l *Literal) isInt() bool {
	return l.Val.Kind == vm.IntKind && l.Val.X == nil && l.Val.Text == "" && l.Val.F == 0 && !l.Val.B
}

func (fn *Function) splitLiterals() {
	intCount := 0
	for i := range fn.Literals {
		l := &fn.Literals[i]
		if l.isInt() {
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

func (fn *Function) planHostChains(producers []*hostLeaf, hasGuardExits bool) {
	var literals []*Literal
	getLiterals := func() []*Literal {
		if literals == nil {
			literals = make([]*Literal, fn.Size)
			for i := range fn.Literals {
				literals[fn.Literals[i].Index] = &fn.Literals[i]
			}
		}
		return literals
	}
	// Scan in order. A later guard can consume preceding argument moves
	// only as far back as the end of the last fused instruction.
	var targets []bool
	first := 0
	for pc, in := range fn.Code {
		if pc < first {
			continue
		}
		var link *hostChain
		switch in.Op {
		case OpCall:
			if producers != nil && producers[in.A] != nil {
				link = fn.hostChain(pc, producers[in.A], getLiterals())
			}
		case OpInterfaceBox:
			link = fn.boxChain(pc, getLiterals())
		}
		if link != nil {
			idx := len(fn.chains)
			if idx >= 1<<16 {
				continue
			}
			fn.chains = append(fn.chains, *link)
			// Keep the producer destination and argument base in the execution stream.
			fn.ensureExec()[pc] = Instruction{Op: OpHostChain, D: Reg(idx), A: in.D, B: in.B}
			first = link.next
			continue
		}
		if !hasGuardExits || in.Op != OpCall || len(fn.guardCalls) >= 1<<16 {
			continue
		}
		callee := fn.Module.code.Funcs[in.A]
		if callee.FastKind != fastGuardExit || callee.GuardExit == nil {
			continue
		}
		if targets == nil {
			targets = vm.JumpTargets(fn.Code)
		}
		call := fn.guardCall(callee, pc, first, targets, getLiterals())
		idx := len(fn.guardCalls)
		fn.guardCalls = append(fn.guardCalls, call)
		fn.ensureExec()[pc-call.moves] = Instruction{Op: OpGuardCall, D: Reg(idx)}
		first = call.next
	}
}

// Fuse dead argument moves so early exits skip copying unused arguments.
func (fn *Function) guardCall(callee *Function, pc, first int, targets []bool, literals []*Literal) guardCall {
	base := fn.Code[pc].B
	call := guardCall{callee: callee, guard: callee.GuardExit, recv: base, next: pc + 1}
	if fn.Size > vm.RegisterSetSize {
		return call
	}
	end := base + Reg(len(callee.Params))
	var used vm.RegisterSet
	used.Add(base)
	for q := pc - 1; q >= first && !targets[q+1]; q-- {
		m := fn.Code[q]
		if m.Op > vm.CopyBool || m.B != 0 || m.D < base || m.D >= end ||
			int(m.D) < len(fn.Params) || literals[m.D] != nil || !fn.DeadAfter(m.D, pc+1) {
			break
		}
		if m.D == call.recv {
			if m.Op != vm.Move {
				break
			}
			call.recv = m.A
		} else if used.Has(m.D) {
			break
		}
		used.Add(m.A)
		call.moves++
	}
	return call
}

// return T{host(args...)}
func (fn *Function) recordAdapter() *hostLeaf {
	n := int(fn.BodyEnd)
	if !fn.smallCall() || n < 4 || len(fn.Results) != 1 || fn.Results[0] != Structure || len(fn.Literals) != 1 {
		return nil
	}
	alloc, init, ret := fn.Code[0], fn.Code[n-2], fn.Code[n-1]
	lit := fn.Literals[0]
	shape, ok := lit.Val.X.(*RecordShape)
	if !ok || len(shape.Zero) != 1 || alloc.Op != OpNewRecord || alloc.A != lit.Index ||
		init.Op != OpInitField || init.D != alloc.D || init.A != 0 || ret.Op != OpReturn || ret.D != alloc.D {
		return nil
	}
	p := newHostLeaf(fn, n)
	if !p.bindAdapter(n-3, init.B, 1) || !fn.CallPlans[0].ReturnsAny {
		return nil
	}
	inputs := fn.hostParams(0)
	if !p.mapArguments(&inputs, 1, nil) {
		return nil
	}
	return &p
}

func (fn *Function) hostChain(pc int, first *hostLeaf, literals []*Literal) *hostChain {
	code := fn.Code
	raw := code[pc].D
	// Only argument lowering emits an in-place box of a fresh record (or a dead temp box).
	if pc+2 >= len(code) {
		return nil
	}
	box := code[pc+1]
	if box.A != raw {
		return nil
	}
	var typ *DynamicType
	end := pc + 2
	switch box.Op {
	case OpInterfaceBox:
		if literals[box.B] == nil {
			return nil
		}
		typ, _ = literals[box.B].Val.X.(*DynamicType)
		if typ == nil || typ.Kind != Structure || typ.Shape == nil || len(typ.Shape.Zero) != 1 {
			return nil
		}
		for end < len(code) && code[end].Op <= vm.CopyBool {
			end++
		}
		if box.D != raw {
			if int(raw) < len(fn.Params) || int(box.D) < len(fn.Params) ||
				literals[raw] != nil || literals[box.D] != nil ||
				!fn.DeadAfter(raw, end+1) || !fn.DeadAfter(box.D, end+1) {
				return nil
			}
		}
	case OpCopyRecord: // A value receiver in its private window.
		if box.D == raw {
			return nil
		}
	default:
		return nil
	}
	if end == len(code) || code[end].Op != OpCall {
		return nil
	}
	call := code[end]
	target := fn.Module.code.Funcs[call.A]
	if typ != nil && target.setter != nil && target.setter.guard.ID == typ.ID {
		inputs := target.hostParams(call.B)
		wrapped, ok := inputs.wrapper(call.B, len(target.Params), box.D, code[pc+2:end], literals)
		if !ok || wrapped != 1 {
			return nil
		}
		s := target.setter
		return &hostChain{
			first:      first,
			setter:     s,
			setterRecv: inputs[0].src - 1,
			setterVal:  raw,
			guard:      s.guardFn,
			next:       end + 1,
			callBounds: callBounds{frames: 2, size: max(first.size, s.size), cost: first.cost + end - pc + s.cost},
		}
	}
	body := target.adapterBody()
	n := len(body)
	if n < 3 {
		return nil
	}
	c := &hostChain{first: first, next: end + 1, last: newHostLeaf(target, n)}
	last := &c.last
	if !last.bindReturn(body) {
		return nil
	}

	inputs := target.hostParams(call.B)
	wrapped, ok := inputs.wrapper(call.B, len(target.Params), box.D, code[pc+2:end], literals)
	if !ok {
		return nil
	}
	// Mark the wrapped record parameter with a sentinel so moves inside target
	// preserve identity and the unprojected wrapper can never reach a host argument.
	inputs[wrapped] = hostOperand{unboxField: wrappedSentinel}
	project := func(in Instruction) (Reg, bool) {
		if typ == nil {
			return raw, in.Op == OpGetField && inputs[in.A].unboxField == wrappedSentinel && in.B == 0 && target.Params[wrapped] == Structure
		}
		if in.Op != OpCall {
			return 0, false
		}
		guard := fn.Module.code.Funcs[in.A]
		if guard.Leaf == nil || guard.Leaf.Guard == nil || guard.Leaf.Guard.ID != typ.ID || guard.Leaf.Result != 0 ||
			c.guard != nil && c.guard != guard {
			return 0, false
		}
		arg := inputs[in.B]
		c.guard = guard
		if arg.unboxField == wrappedSentinel {
			last.projectCost += projectionHit
			return raw, true
		}
		if !arg.directInput() {
			return 0, false
		}
		src := arg.src - 1
		if literals[src] == nil || literals[src].Boxed == Void {
			return 0, false
		}
		last.projectCost += projectionMiss
		return src, true
	}
	if !last.mapArguments(&inputs, 0, project) || typ != nil && c.guard == nil {
		return nil
	}
	last.cost += last.projectCost
	last.finalizeFast()
	c.frames = 2
	c.size = last.size
	if c.guard != nil {
		c.size += c.guard.Size
	}
	c.size = max(first.size, c.size)
	c.cost = first.cost + end - pc + last.cost
	c.lastDst = call.D
	return c
}

// Bypass opInterfaceBox of a script record when its sole consumer is a
// hostLeaf that immediately projects a field from that exact record type.
func (fn *Function) boxChain(pc int, literals []*Literal) *hostChain {
	code := fn.Code
	box := code[pc]
	if pc+1 >= len(code) || literals[box.B] == nil {
		return nil
	}
	typ, _ := literals[box.B].Val.X.(*DynamicType)
	if typ == nil || typ.Kind != Structure || typ.Shape == nil {
		return nil
	}
	end := pc + 1
	for end < len(code) && code[end].Op <= vm.CopyBool {
		end++
	}
	if end >= len(code) || code[end].Op != OpCall {
		return nil
	}
	call := code[end]
	target := fn.Module.code.Funcs[call.A]
	hl := target.HostLeaf
	if hl == nil || hl.guardFn == nil || hl.forward != 0 {
		return nil
	}
	inputs := target.hostParams(call.B)
	wrapped, ok := inputs.wrapper(call.B, len(target.Params), box.D, code[pc+1:end], literals)
	if !ok {
		return nil
	}
	if int(box.D) < len(fn.Params) || literals[box.D] != nil {
		return nil
	}
	if !fn.DeadAfter(box.D, end+1) {
		return nil
	}
	for _, m := range code[pc+1 : end] {
		if int(m.D) < len(fn.Params) || literals[m.D] != nil || !fn.DeadAfter(m.D, end+1) {
			return nil
		}
	}
	last := *hl
	last.args = make([]hostOperand, len(hl.args))
	matched := false
	for j, arg := range hl.args {
		if int(arg.src) == wrapped {
			if arg.guard == nil || arg.guard.ID != typ.ID {
				return nil
			}
			arg.src = box.A
			arg.guard = nil
			arg.unboxField = arg.guardField + 1
			last.guardCount--
			last.projectCost += projectionHit
			matched = true
		} else {
			arg.src = inputs[arg.src].src - 1
		}
		last.args[j] = arg
	}
	if !matched {
		return nil
	}
	if last.store.pc != 0 {
		last.store.src = inputs[last.store.src].src - 1
	}
	last.finalizeFast()
	return &hostChain{
		last:       last,
		guard:      hl.guardFn,
		next:       end + 1,
		lastDst:    call.D,
		callBounds: callBounds{frames: 2, size: last.size, cost: (end - pc) + last.cost},
	}
}

// Trace the end of the private argument window back to the caller.
// Only scalar literals can follow the wrapper. They never match a record
// assertion and cannot fault or have side effects.
func (args *hostInputs) wrapper(base Reg, count int, raw Reg, moves []Instruction, literals []*Literal) (int, bool) {
	if len(moves) == 0 {
		if count >= 1 && raw == base+Reg(count-1) {
			return count - 1, true
		}
		return 0, false
	}
	start := count - len(moves)
	if count < 2 || start < 0 || moves[0].A != raw {
		return 0, false
	}
	for j, m := range moves {
		if m.D != base+Reg(start+j) {
			return 0, false
		}
		if j > 0 && (literals[m.A] == nil || literals[m.A].Boxed == Void) {
			return 0, false
		}
		args[start+j].src = m.A + 1
	}
	return start, true
}
