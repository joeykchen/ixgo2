package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

const (
	adapterGeneric uint8 = iota
	adapterPair
	adapterUpdate
	adapterGetter
	adapterVoid
	adapterBorrow
	adapterTriple
)

const wrappedSentinel = Reg(0xffff)

// A static adapter can read arguments directly from its caller, including
// through one forwarding function. Keep the original host register numbers:
// CallFrame.Site exposes them and two arguments need not be adjacent.
type hostLeaf struct {
	pair            directPair
	Bound           *hostBinding
	mode            uint8
	returnsAny      bool
	pass            uint16    // arguments that must miss a script interface before entering the host
	target          *Function // nil for an empty procedure
	path            []Reg     // checked non-nil receiver path of a native method
	guardFn         *Function // optional projection invoked on an argument
	args            []hostOperand
	result          Reg
	forward, hostPC int         // PCs after the optional forwarding call and the host call
	projectCost     int         // instructions in projections with a known outcome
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
	b, a := p.Bound, p.args
	if b == nil {
		return
	}
	switch len(a) {
	case 0:
		if b.voidFn != nil && len(p.target.Results) == 0 {
			p.mode = adapterVoid
		}
	case 1:
		if p.store.pc == 0 && b.mirror != nil && b.invoke != nil && a[0].pc != 0 &&
			p.target.Size <= len(hostScratch{}.window) {
			p.mode = adapterGetter
		}
	case 2:
		if b.Pair == nil || a[1].pc != 0 {
			return
		}
		switch {
		case p.store.pc == 0 && !a[0].projected() && !a[1].projected():
			p.pair = directPair{b.Pair, a[0].src, a[1].src, a[0].field, a[0].pc}
			p.mode = adapterPair
		case b.update != nil && p.store.pc != 0 && a[0].pc != 0 && a[0].field != 0 &&
			a[0].src == p.store.src && a[0].field == p.store.field:
			p.mode = adapterUpdate
		default:
			p.mode = adapterBorrow
		}
	case 3:
		// A failed later borrow must not replay a projection or its refund.
		if b.Triple == nil || p.store.pc != 0 || a[2].pc != 0 || a[1].pc != 0 && a[0].projected() {
			return
		}
		p.mode = adapterBorrow
		if a[1].pc == 0 && !a[0].projected() && !a[1].projected() && !a[2].projected() {
			p.mode = adapterTriple
		}
	}
}

type hostOperand struct {
	src, dst   Reg
	field, pc  Reg          // nonzero PC after a pointer read (or store-back), for fault attribution
	guard      *DynamicType // optional runtime guarded-field projection
	guardField Reg
	guardID    Reg // identifies the guard call across argument copies
	unboxField Reg // one-based field index for a statically proven record unbox
}

// Sources are one-based until binding. Zero marks an unavailable value.
type hostInputs [plan.LeafSlots]hostOperand

func (a hostOperand) projected() bool { return a.guard != nil || a.unboxField != 0 }

func (a hostOperand) directInput() bool {
	return a.src != 0 && a.pc == 0 && !a.projected()
}

func (fn *FunctionCode) hostParams(base Reg) (args hostInputs) {
	for j := range fn.Params {
		args[j].src = base + Reg(j) + 1
	}
	return
}

func (fn *Function) adapterBody() []Instruction {
	if !fn.smallCall() || len(fn.Literals) != 0 {
		return nil
	}
	return plan.ReturningBody(fn.Code, fn.BodyEnd)
}

func (fn *Function) planHostLeaf() *hostLeaf {
	if len(fn.CallPlans) == 1 && fn.CallPlans[0].Method {
		return fn.planHostMethod()
	}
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
		return new(p)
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
			if !in.Op.IsCopy() {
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
	return new(p)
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
	site := p.target.CallPlans[0]
	if site.Origin.Signature == "" || site.Origin.Private || site.Table || site.Boxed != nil || site.usesInstance() ||
		site.Out != wantOut || site.In > plan.LeafSlots {
		return false
	}
	p.hostPC, p.result, p.returnsAny = pc+1, host.D, p.target.Calls[0].CheckResults
	// The binding can serve multiple call sites. Keep this register window
	// on a private copy so the leaf can invoke the host directly.
	if p.Bound = site.binding; p.Bound != nil && p.Bound.invoke != nil {
		b := *site.binding
		b.Site = b.Site.at(host.D, site.X, site.Y)
		p.Bound = &b
	}
	return true
}

// The observer checks one projection function per adapter.
func (p *hostLeaf) bindGuard(g *Function) bool {
	if g.Leaf == nil || g.Leaf.Guard == nil || p.guardFn != nil && p.guardFn != g {
		return false
	}
	p.guardFn = g
	return true
}

func (p *hostLeaf) mapArguments(inputs *hostInputs, start int, project func(Instruction) (Reg, bool)) bool {
	reads, guards := 0, 0
	for pc := start; pc < p.hostPC-1; pc++ {
		in := p.target.Code[pc]
		if project != nil && int(in.D) < len(p.target.Params) {
			return false
		}
		switch {
		case in.Op.IsCopy():
			inputs[in.D] = inputs[in.A]
		case (in.Op == OpCall || in.Op == OpGetField) && project != nil:
			src, ok := project(in)
			if !ok {
				return false
			}
			inputs[in.D] = hostOperand{src: src + 1}
		case in.Op == OpCall:
			g := p.target.Module.code.Funcs[in.A]
			if !p.bindGuard(g) || !inputs[in.B].directInput() {
				return false
			}
			if g.Leaf.Guard.Kind.IsInterface() {
				// Check the original input once even if several calls reuse it.
				// Each call still costs one complete miss.
				inputs[in.D] = inputs[in.B]
				p.pass |= 1 << (inputs[in.D].src - 1)
				p.projectCost += projectionMiss
				continue
			}
			inputs[in.D] = hostOperand{
				src: inputs[in.B].src, guard: g.Leaf.Guard,
				guardField: g.Leaf.Result, guardID: Reg(guards),
			}
			guards++
		case in.Op == OpReadRef && inputs[in.A].pc == 0 && inputs[in.A].unboxField == 0 && p.projectCost == 0 && guards == 0:
			inputs[in.D] = hostOperand{src: inputs[in.A].src, field: in.B, pc: Reg(pc + 1)}
			reads++
		default:
			return false
		}
	}
	return p.bindInputs(inputs, reads, guards)
}

// Keep each potentially faulting read in order. Every guard must reach
// one argument because a miss refunds part of that specific call.
func (p *hostLeaf) bindInputs(inputs *hostInputs, reads, guards int) bool {
	site := p.target.CallPlans[0]
	if reads+guards > site.In {
		return false
	}
	p.args = make([]hostOperand, site.In)
	var last Reg
	var seenGuard [plan.LeafSlots]bool
	usedGuards := 0
	for j := range p.args {
		dst := site.X + Reg(j)
		if site.In == 2 && j == 1 {
			dst = site.Y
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
			if seenGuard[x.guardID] {
				return false
			}
			seenGuard[x.guardID] = true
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
	p.cost += p.projectCost
	if guards > 0 || p.pass != 0 {
		p.guardCount = guards
		p.cost += guards * projectionHit
		p.size += p.guardFn.Size
		p.frames++
	}
	return true
}

// Keep the original host call in the image and word dispatcher. Tagged frames
// need instance state even under tracing. Finalizers already emit OpGC.
func (fn *Function) planRuntimeHosts(gc bool) {
	for j := range fn.CallPlans {
		p := &fn.CallPlans[j]
		if p.usesInstance() || gc && explicitGC(p) {
			fn.rewriteRuntimeHosts(gc)
			return
		}
	}
}

func (fn *Function) rewriteRuntimeHosts(gc bool) {
	for pc, in := range fn.Code {
		if in.Op != vm.Host {
			continue
		}
		p := &fn.CallPlans[in.A]
		switch {
		case p.usesInstance():
			fn.ensureExec()[pc].Op = opInstanceHost
		case gc && explicitGC(p):
			fn.ensureExec()[pc] = Instruction{Op: OpGC}
		}
	}
}

// Only specialize sites still using ordinary host dispatch.
func (fn *Function) planDirectHost(pc int, in Instruction) {
	idx := int(in.A)
	if idx >= len(fn.CallPlans) || fn.ExecutionCode()[pc].Op != vm.Host {
		return
	}
	p := &fn.CallPlans[idx]
	b := p.binding
	if b == nil || b.invoke == nil || p.Table || p.Boxed != nil {
		return
	}
	if fn.hostCalls == nil {
		fn.hostCalls = make([]boundHostCall, len(fn.CallPlans))
	}
	site := b.Site.at(in.D, p.X, p.Y)
	if prev := &fn.hostCalls[idx]; prev.invoke != nil && prev.site != site {
		return
	}
	fn.hostCalls[idx] = boundHostCall{invoke: b.invoke, site: site, layout: b.layout}
	fn.ensureExec()[pc] = Instruction{Op: OpDirectHost, D: in.D, A: in.A}
}

// return T{host(args...)}
func (fn *Function) recordAdapter() *hostLeaf {
	n := len(plan.ReturningBody(fn.Code, fn.BodyEnd))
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
	if !p.bindAdapter(n-3, init.B, 1) || !p.returnsAny {
		return nil
	}
	inputs := fn.hostParams(0)
	// A producer in a chain has no interface preflight of its own.
	if !p.mapArguments(&inputs, 1, nil) || p.pass != 0 {
		return nil
	}
	p.finalizeFast()
	return new(p)
}
