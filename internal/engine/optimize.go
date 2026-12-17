package engine

import (
	"slices"

	"github.com/goplus/ixgo2/internal/vm"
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

// A leaf runs in the next register window without pushing a frame.
// Keep original code for observation, stack faults and budget boundaries.
const leafLimit = 6 // includes the return, after copy and field forwarding
const leafSlots = 16

type leafPlan struct {
	Fields, Ops []Instruction
	Result      Reg
	deref       bool         // field of an ordinary script pointer; foreign and nil pointers use the full call
	Borrow      bool         // one read-only record parameter
	Guard       *DynamicType // read one field of a matching boxed record
}

func (fn *Function) smallCall() bool { return fn.smallCallBlocker() == "" }

func (fn *Function) smallCallBlocker() string {
	n := int(fn.BodyEnd)
	switch {
	case n > 2*leafLimit || n > len(fn.Code):
		return "body exceeds instruction limit"
	case fn.Size > leafSlots:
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

func (fn *Function) planLeaf(report *FunctionPlan) *leafPlan {
	n := int(fn.BodyEnd)
	if reason := fn.smallCallBlocker(); reason != "" {
		return report.skipLeaf(reason)
	}
	if n == 0 || len(fn.Results) == 0 {
		return report.skipLeaf("requires a return value")
	}
	if n == 2 && len(fn.Params) == 1 && fn.Params[0] == PointerKind && fn.Results[0].wordKind() {
		read, ret := fn.Code[0], fn.Code[1]
		if read.Op == OpReadRef && read.A == 0 && ret.Op == OpReturn && ret.D == read.D {
			return &leafPlan{deref: true, Result: read.B}
		}
	}
	if fn.Results[0] == AnyKind {
		if leaf := fn.planGuardedField(); leaf != nil {
			return leaf
		}
		return report.skipLeaf("no guarded field projection")
	}
	if !fn.Results[0].wordKind() && fn.Results[0] != Text {
		if report != nil {
			report.LeafReason = "unsupported result type " + fn.Results[0].String()
		}
		return nil
	}
	ret := fn.Code[n-1]
	if ret.Op != OpReturn {
		return report.skipLeaf("expected return at pc %d", n-1)
	}
	// A single definition per slot lets copies name their original value.
	// Do not follow rewrites or move a read across a possible write or fault.
	var from [leafSlots]Reg
	for j, k := range fn.Params {
		if !k.wordKind() && k != Text && k != Structure {
			return report.skipLeaf("unsupported parameter %d", j+1)
		}
		from[j] = Reg(j + 1)
	}
	for _, l := range fn.Literals {
		if l.Val.X != nil {
			return report.skipLeaf("boxed literal in r%d", int(l.Index))
		}
		from[l.Index] = l.Index + 1
	}
	var fields, ops [leafLimit]Instruction
	loads, nops := 0, 0
	for pc, in := range fn.Code[:n-1] {
		if in.Op != OpGetField && in.Op > vm.CopyBool && !leafMath(in.Op) {
			return report.skipLeaf("unsupported instruction at pc %d", pc)
		}
		if from[in.D] != 0 {
			return report.skipLeaf("multiple writes to r%d", int(in.D))
		}
		if from[in.A] == 0 {
			return report.skipLeaf("unknown operand r%d", int(in.A))
		}
		in.A = from[in.A] - 1
		switch in.Op {
		case vm.CopyInt, vm.CopyFloat, vm.CopyBool, vm.Move:
			from[in.D] = in.A + 1
			continue
		case OpGetField:
			if int(in.A) >= len(fn.Params) || fn.Params[in.A] != Structure {
				return report.skipLeaf("field access on non-parameter r%d", int(in.A))
			}
			for _, old := range fields[:loads] {
				if old.A == in.A && old.B == in.B {
					from[in.D] = old.D + 1
					break
				}
			}
			if from[in.D] != 0 {
				continue
			}
			fields[loads] = in
			loads++
		default:
			if in.Op != vm.IAddImm {
				if from[in.B] == 0 {
					return report.skipLeaf("unknown operand r%d", int(in.B))
				}
				in.B = from[in.B] - 1
			}
			ops[nops] = in
			nops++
		}
		from[in.D] = in.D + 1
		if loads+nops >= leafLimit {
			return report.skipLeaf("more than %d instructions", leafLimit)
		}
	}
	if from[ret.D] == 0 {
		return report.skipLeaf("unknown return register r%d", int(ret.D))
	}
	return &leafPlan{
		Fields: slices.Clone(fields[:loads]),
		Ops:    slices.Clone(ops[:nops]),
		Result: from[ret.D] - 1,
		Borrow: len(fn.Params) == 1 && fn.Params[0] == Structure,
	}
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
	return &leafPlan{Guard: t, Result: field.B}
}

func (p *leafPlan) guardedField(i *Instance, x Slot, left *int) Slot {
	// Charge exactly the original instructions through the selected return.
	if v, ok := i.matchRecord(x.X, p.Guard); ok {
		*left -= projectionHit
		return readStorage(v.value.X.(Fields)[p.Result])
	}
	*left -= projectionMiss
	return x
}

func leafMath(op Opcode) bool {
	switch op {
	case vm.IAddImm, vm.IAdd, vm.ISub, vm.IMul, vm.And, vm.Or, vm.Xor, vm.AndNot,
		vm.FAdd, vm.FSub, vm.FMul, vm.FDiv,
		vm.IMin, vm.IMax, vm.UMin, vm.UMax, vm.FMin, vm.FMax:
		return true
	}
	return op >= vm.IEq && op <= vm.FGe || op == vm.BEq || op == vm.BNe
}

func (f *Func) allowLeaf(fn *Function, left int) bool {
	if int(fn.BodyEnd) > left || len(f.state.Frames) >= MaxCallFrames {
		return false
	}
	return f.canElideCalls() || f.unobserved(fn)
}

// Only the arithmetic remains after loading the fields of read-only
// value parameters. Both layouts use the ordinary VM for those operations.
func (p *leafPlan) run(fn *Function, r, args []Slot) Slot {
	copyRegisters(r, args)
	for _, l := range fn.Literals {
		r[l.Index] = l.Val
	}
	for _, load := range p.Fields {
		r[load.D] = readStorage(r[load.A].X.(Fields)[load.B])
	}
	if n := len(p.Ops); n != 0 {
		vm.RunValues(p.Ops, r, 0, &n, nil, nil, nil, nil)
	}
	v := r[p.Result]
	clear(r)
	return v
}

func (p *leafPlan) runWords(r []vm.Word) vm.Word {
	if n := len(p.Ops); n != 0 {
		vm.RunWords(p.Ops, r, 0, &n, nil, nil, nil, nil)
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
		if read.B != receiver || child.Leaf == nil || !child.Leaf.deref || child.Results[0] != Boolean {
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
	if v := scriptCell(arg, g.parent); v != nil {
		if g.field != 0 {
			rec, _ := v.X.(Fields)
			if rec == nil {
				return false
			}
			v = &rec[g.field-1]
		}
		return v.Kind != viewKind && v.B == g.when
	}
	return false
}
