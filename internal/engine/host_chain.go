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
	// At most one site per instruction, so both indexes fit in Reg.
	var sites fusedCalls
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
			link = fn.hostChain(pc, nil, getLiterals())
		}
		if link != nil {
			idx := len(sites.chains)
			sites.chains = append(sites.chains, *link)
			// Keep the producer destination and argument base in the execution stream.
			fn.ensureExec()[pc] = Instruction{Op: OpHostChain, D: Reg(idx), A: in.D, B: in.B}
			first = link.next
			continue
		}
		if !hasGuardExits || in.Op != OpCall {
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
		idx := len(sites.guardCalls)
		sites.guardCalls = append(sites.guardCalls, call)
		fn.ensureExec()[pc-call.moves] = Instruction{Op: OpGuardCall, D: Reg(idx)}
		first = call.next
	}
	if len(sites.chains)+len(sites.guardCalls) != 0 {
		fn.fusedCalls = new(sites)
	}
}

// Fusion can discard a temporary only if no later instruction reads it.
// Parameters and literals keep their original register assignments.
func (fn *Function) deadTemp(r Reg, next int, literals []*Literal) bool {
	return int(r) >= len(fn.Params) && literals[r] == nil && fn.DeadAfter(r, next)
}

// Both forms pass a record to a single consumer, possibly through a box
// followed by literal argument copies. A producer supplies just its field.
// Without a producer the input register still holds the whole record.
func (fn *Function) hostChain(pc int, first *hostLeaf, literals []*Literal) *hostChain {
	code := fn.Code
	boxPC := pc
	if first != nil {
		boxPC++
		if boxPC >= len(code) || code[boxPC].A != code[pc].D {
			return nil
		}
	}
	box := code[boxPC]
	end := plan.CopyCall(code, boxPC+1)
	if end < 0 {
		return nil
	}
	call := code[end]
	target := fn.Module.code.Funcs[call.A]
	args := chainInputs{raw: box.A, literals: literals}
	if !args.bind(fn, target, boxPC, end, first != nil) {
		return nil
	}
	c := &hostChain{first: first, next: end + 1, lastDst: call.D}
	c.frames, c.cost = 2, end-pc
	if first == nil {
		if !c.unbox(target.HostLeaf, &args) {
			return nil
		}
	} else {
		c.cost += first.cost
		if setter := target.setter; args.typ != nil && setter != nil && setter.guard.ID == args.typ.ID {
			if args.wrapped != 1 {
				return nil
			}
			c.setter, c.guard = setter, setter.guardFn
			c.setterRecv, c.setterVal = args.inputs[0].src-1, args.raw
			c.size, c.cost = max(first.size, setter.size), c.cost+setter.cost
			return c
		}
		if !c.forwardRecord(target, &args) {
			return nil
		}
		if c.guard != nil {
			c.size = c.guard.Size
		}
	}
	c.last.finalizeFast()
	c.cost += c.last.cost
	c.size += c.last.size
	if first != nil {
		c.size = max(first.size, c.size)
	}
	return c
}

type chainInputs struct {
	inputs   hostInputs
	typ      *DynamicType
	raw      Reg
	wrapped  int
	literals []*Literal
}

func (a *chainInputs) boxedLiteral(src Reg) bool {
	return a.literals[src] != nil && a.literals[src].Boxed != Void
}

func (a *chainInputs) bind(fn, target *Function, pc, end int, produced bool) bool {
	box, call := fn.Code[pc], fn.Code[end]
	moves := fn.Code[pc+1 : end]
	switch box.Op {
	case OpCopyRecord: // A value receiver in its private window.
		if !produced || box.D == box.A || len(moves) != 0 {
			return false
		}
	case OpInterfaceBox:
		if lit := a.literals[box.B]; lit != nil {
			a.typ, _ = lit.Val.X.(*DynamicType)
		}
		if a.typ == nil || a.typ.Kind != Structure || a.typ.Shape == nil {
			return false
		}
		if produced {
			if len(a.typ.Shape.Zero) != 1 {
				return false
			}
			// Only argument lowering boxes a fresh record in place.
			if box.D != box.A && (!fn.deadTemp(box.A, end+1, a.literals) || !fn.deadTemp(box.D, end+1, a.literals)) {
				return false
			}
		} else {
			hl := target.HostLeaf
			if hl == nil || hl.guardFn == nil || hl.forward != 0 {
				return false
			}
			for _, m := range fn.Code[pc:end] {
				if !fn.deadTemp(m.D, end+1, a.literals) {
					return false
				}
			}
		}
	default:
		return false
	}
	wrapped, ok := plan.WrappedArgument(call.B, len(target.Params), box.D, moves, a.boxedLiteral)
	if !ok {
		return false
	}
	a.wrapped, a.inputs = wrapped, target.hostParams(call.B)
	for j, m := range moves {
		a.inputs[wrapped+j].src = m.A + 1
	}
	return true
}

func (c *hostChain) forwardRecord(target *Function, a *chainInputs) bool {
	body := target.adapterBody()
	if len(body) < 3 {
		return false
	}
	c.last = newHostLeaf(target, len(body))
	if !c.last.bindReturn(body) {
		return false
	}
	// Preserve the wrapper's identity across moves. Only a projection
	// can turn it back into a host argument.
	a.inputs[a.wrapped] = hostOperand{unboxField: wrappedSentinel}
	project := func(in Instruction) (Reg, bool) {
		if a.typ == nil {
			return a.raw, in.Op == OpGetField && a.inputs[in.A].unboxField == wrappedSentinel && in.B == 0 && target.Params[a.wrapped] == Structure
		}
		if in.Op != OpCall {
			return 0, false
		}
		guard := target.Module.code.Funcs[in.A]
		if guard.Leaf == nil || guard.Leaf.Guard == nil || guard.Leaf.Guard.ID != a.typ.ID || guard.Leaf.Result != 0 ||
			c.guard != nil && c.guard != guard {
			return 0, false
		}
		c.guard = guard
		arg := a.inputs[in.B]
		if arg.unboxField == wrappedSentinel {
			c.last.projectCost += projectionHit
			return a.raw, true
		}
		if !arg.directInput() || !a.boxedLiteral(arg.src-1) {
			return 0, false
		}
		c.last.projectCost += projectionMiss
		return arg.src - 1, true
	}
	if !c.last.mapArguments(&a.inputs, 0, project) || a.typ != nil && c.guard == nil {
		return false
	}
	c.last.cost += c.last.projectCost
	return true
}

// Retain a private argument list so other calls keep their runtime guards.
func (c *hostChain) unbox(leaf *hostLeaf, a *chainInputs) bool {
	c.guard, c.last = leaf.guardFn, *leaf
	last := &c.last
	last.args = make([]hostOperand, len(leaf.args))
	for j, arg := range leaf.args {
		if int(arg.src) == a.wrapped {
			if arg.guard == nil || arg.guard.ID != a.typ.ID {
				return false
			}
			arg.src, arg.guard, arg.unboxField = a.raw, nil, arg.guardField+1
			last.guardCount--
			last.projectCost += projectionHit
		} else {
			arg.src = a.inputs[arg.src].src - 1
		}
		last.args[j] = arg
	}
	if last.store.pc != 0 {
		last.store.src = a.inputs[last.store.src].src - 1
	}
	return last.guardCount < leaf.guardCount
}
