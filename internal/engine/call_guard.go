package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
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

func (fn *FunctionCode) testsNilReceiver(in Instruction) bool {
	return in.Op == OpPointerEqual && in.A == 0 && fn.nilLiteral(in.B)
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
	if fn.testsNilReceiver(code[0]) && code[1].Op == vm.True && code[1].A == code[0].D {
		pc = 2
	}
	var receiver Reg
	if in := code[pc]; in.Op == OpFieldAddr && in.A == 0 {
		receiver, g.parent = in.D, in.B
		pc++
	}
	when, ok := plan.ReturnBranch(code, pc)
	if !ok {
		return nil
	}
	g.when = when
	read := code[pc]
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
	body := plan.ReturningBody(fn.Code, fn.BodyEnd)
	n := len(body)
	if n < 3 {
		return nil
	}
	s := fieldSetter{target: fn}
	pc := 0
	if n >= 4 && fn.testsNilReceiver(body[0]) {
		switch {
		case body[1].Op == vm.True && body[1].A == body[0].D && int(body[1].D) == n-1:
			s.costNil = 3 // opPointerEqual + vm.True + opReturn
			pc = 2
		case n >= 5 && body[1].Op == vm.Not && body[1].A == body[0].D &&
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
	call, ok := plan.ForwardedCall(body[pc:n-2], 1, vm.CopyBool)
	wr := body[n-2]
	if !ok || wr.Op != OpWriteRef || wr.D != 0 || wr.B != call.D {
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
	call, ok := plan.ForwardedCall(body[1:], body[0].D, vm.Move)
	if !ok {
		return nil
	}
	cb, scope := fn.Module.code.Funcs[body[0].A], fn.Module.code.Funcs[call.A]
	exit, ok := scope.scopeExits[cb]
	if !ok || cb.Captures[exit.capture].Src != 0 {
		return nil
	}
	// A proven no-op consumes just the call already charged by the VM.
	// Charging an unused body here would intermittently allocate closures
	// when a polling quantum ends in the middle of that body.
	return &returnGuard{scope: &exit, callBounds: callBounds{
		frames: 2 + exit.frames, size: fn.Size + scope.Size + exit.slots,
	}}
}
