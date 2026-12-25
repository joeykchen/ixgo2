package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// A shortcut must fit the budget and the entire stack it replaces.
// A plan that touches registers needs an allocated window. A skipped
// call with no writes needs only the logical space below maxSlots.
type callBounds struct {
	cost, size, frames int
}

func (b callBounds) fits(left, room, depth int) bool {
	return b.cost <= left && b.size <= room && depth+b.frames <= MaxCallFrames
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

// A wrapper may box its parameters and pass a single closure to the scope.
// Test the original receiver at the caller before allocating any of these.
func (fn *Function) scopedGuard() *returnGuard {
	body := fn.Code[:fn.BodyEnd]
	if len(body) > 0 && body[len(body)-1].Op == OpReturn {
		body = body[:len(body)-1]
	}
	for len(body) > 0 && body[0].Op == OpBox {
		if body[0].D != body[0].A || int(body[0].A) >= len(fn.Params) {
			return nil
		}
		body = body[1:]
	}
	if len(body) < 2 || body[0].Op != OpClosure {
		return nil
	}
	cb, arg := fn.Module.code.Funcs[body[0].A], body[0].D
	body = body[1:]
	for len(body) > 0 && body[0].Op == vm.Move && body[0].A == arg {
		arg = body[0].D
		body = body[1:]
	}
	if len(body) != 1 || body[0].Op != OpCall || body[0].B != arg {
		return nil
	}
	scope := fn.Module.code.Funcs[body[0].A]
	plan, ok := scope.scopeExits[cb]
	if !ok || cb.Captures[plan.capture].Src != 0 {
		return nil
	}
	// A proven no-op consumes just the call already charged by the VM.
	// Charging an unused body here would intermittently allocate closures
	// when a polling quantum ends in the middle of that body.
	return &returnGuard{scope: &plan, callBounds: callBounds{
		frames: 2 + plan.frames, size: fn.Size + scope.Size + plan.slots,
	}}
}
