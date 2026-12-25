package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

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
type hostInputs [plan.LeafSlots]hostOperand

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
	site := p.target.CallPlans[0]
	if site.Origin.Signature == "" || site.Origin.Private || site.Table || site.Boxed != nil ||
		site.Out != wantOut || site.In > plan.LeafSlots {
		return false
	}
	p.hostPC, p.result = pc+1, host.D
	// The binding can serve multiple call sites. Keep this register window
	// on a private copy so the leaf can invoke the host directly.
	if p.Bound = site.binding; p.Bound != nil && p.Bound.invoke != nil {
		b := *site.binding
		b.Site = b.Site.at(host.D, site.X, site.Y)
		p.Bound = &b
	}
	return true
}

func (p *hostLeaf) mapArguments(inputs *hostInputs, start int, project func(Instruction) (Reg, bool)) bool {
	site := p.target.CallPlans[0]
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
	p.args = make([]hostOperand, site.In)
	var last Reg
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
	p.finalizeFast()
	return &p
}
