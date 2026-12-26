package engine

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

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
	if body.Borrow && len(fn.Literals) == 0 && len(body.Fields) != 0 {
		body.Getter = len(body.Ops) == 0 && len(body.Fields) == 1 && body.Result == body.Fields[0].D
		if fn.Results[0].wordKind() {
			body.FieldKind = body.ReceiverOperands()
		}
	}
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
	vm.CopyRegisters(child[1:], r[recv+1:end])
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

func (fn *FunctionCode) loadLiterals(r []Slot) {
	for i := range fn.Literals {
		l := &fn.Literals[i]
		r[l.Index] = l.Val
	}
}

// Keep the record outside the register file. If a field could carry a
// nested record or a live view, retry with the ordinary receiver copy.
func (fn *Function) evalReceiver(r []Slot, fields Fields) (Slot, int) {
	fn.loadLiterals(r)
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

// A read-only receiver can project a field without copying the receiver
// into the child window. Resolve live cells before publishing the result.
func (p *leafPlan) run(fn *Function, r, args []Slot) Slot {
	if p.Getter {
		return storage.Read(args[0].X.(Fields)[p.Fields[0].B])
	}
	if p.FieldKind != 0 {
		if result, ok := p.receiverWords(args[0].X.(Fields), fn.Results[0]); ok {
			return result
		}
	}
	vm.CopyRegisters(r, args)
	return p.eval(fn, r)
}

// Use the instruction's operand kind. A field may be an untagged zero or
// contain an old tag after a typed write. Leave live cells to the slot VM.
func (p *leafPlan) receiverWords(fields Fields, result Kind) (Slot, bool) {
	var w [vm.LeafSlots]vm.Word
	for _, load := range p.Fields {
		field := &fields[load.B]
		if field.Kind == storage.ViewKind {
			return Slot{}, false
		}
		switch p.FieldKind {
		case vm.IntKind:
			w[load.D] = vm.IntWord(field.I)
		case vm.FloatKind:
			w[load.D] = vm.FloatWord(field.F)
		case vm.BoolKind:
			w[load.D] = vm.BoolWord(field.B)
		}
	}
	return unpackWord(p.runWords(w[:]), result), true
}

func (p *leafPlan) eval(fn *Function, r []Slot) Slot {
	fn.loadLiterals(r)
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

func (p *leafPlan) runWords(r []vm.Word) vm.Word {
	return vm.EvalLeaf(p.Ops, p.Result, r)
}
