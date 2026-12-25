package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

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
		call := guardCall{callee: callee, guard: callee.GuardExit, recv: in.B, next: pc + 1}
		if fn.Size <= vm.RegisterSetSize {
			if targets == nil {
				targets = vm.JumpTargets(fn.Code)
			}
			literals := getLiterals()
			call.recv, call.moves = plan.GuardMoves(fn.Code[first:pc+1], targets[first:pc+1], len(callee.Params), func(dst Reg) bool {
				return fn.deadTemp(dst, pc+1, literals)
			})
		}
		idx := len(fn.guardCalls)
		fn.guardCalls = append(fn.guardCalls, call)
		fn.ensureExec()[pc-call.moves] = Instruction{Op: OpGuardCall, D: Reg(idx)}
		first = call.next
	}
}

// Fusion can discard a temporary only if no later instruction reads it.
// Parameters and literals keep their original register assignments.
func (fn *Function) deadTemp(r Reg, next int, literals []*Literal) bool {
	return int(r) >= len(fn.Params) && literals[r] == nil && fn.DeadAfter(r, next)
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
	end := plan.CopyCall(code, pc+2)
	if end < 0 {
		return nil
	}
	switch box.Op {
	case OpInterfaceBox:
		if literals[box.B] == nil {
			return nil
		}
		typ, _ = literals[box.B].Val.X.(*DynamicType)
		if typ == nil || typ.Kind != Structure || typ.Shape == nil || len(typ.Shape.Zero) != 1 {
			return nil
		}
		if box.D != raw && (!fn.deadTemp(raw, end+1, literals) || !fn.deadTemp(box.D, end+1, literals)) {
			return nil
		}
	case OpCopyRecord: // A value receiver in its private window.
		if box.D == raw || end != pc+2 {
			return nil
		}
	default:
		return nil
	}
	call := code[end]
	target := fn.Module.code.Funcs[call.A]
	inputs, wrapped, ok := target.wrapperInputs(call.B, box.D, code[pc+2:end], literals)
	if !ok {
		return nil
	}
	if typ != nil && target.setter != nil && target.setter.guard.ID == typ.ID {
		if wrapped != 1 {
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
	end := plan.CopyCall(code, pc+1)
	if end < 0 {
		return nil
	}
	call := code[end]
	target := fn.Module.code.Funcs[call.A]
	hl := target.HostLeaf
	if hl == nil || hl.guardFn == nil || hl.forward != 0 {
		return nil
	}
	inputs, wrapped, ok := target.wrapperInputs(call.B, box.D, code[pc+1:end], literals)
	if !ok || !fn.deadTemp(box.D, end+1, literals) {
		return nil
	}
	for _, m := range code[pc+1 : end] {
		if !fn.deadTemp(m.D, end+1, literals) {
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

func (fn *FunctionCode) wrapperInputs(base, raw Reg, moves []Instruction, literals []*Literal) (args hostInputs, wrapped int, ok bool) {
	wrapped, ok = plan.WrappedArgument(base, len(fn.Params), raw, moves, func(r Reg) bool {
		return literals[r] != nil && literals[r].Boxed != Void
	})
	if ok {
		args = fn.hostParams(base)
		for j, m := range moves {
			args[wrapped+j].src = m.A + 1
		}
	}
	return
}
