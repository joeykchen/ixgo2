package engine

import (
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func (k Kind) wordKind() bool { return Integer <= k && k <= Boolean }

// Only inputs and constants are live at the first branch. The guarded
// block either panics or sends a fixed message to a void host function.
// scalarCode rejects jumps back into the block.
func (f *Function) entryGuard() (int, *Slot) {
	if len(f.Code) < 3 {
		return 0, nil
	}
	j := f.Code[0]
	end := int(j.D)
	if j.Op < vm.True || j.Op >= vm.NextImm || (end != 2 && end != 3) || end >= len(f.Code) {
		return 0, nil
	}
	h := f.Code[1]
	if end == 2 && h.Op == OpPanic {
		return end, nil
	}
	if h.Op != vm.Host || int(h.A) >= len(f.Calls) {
		return 0, nil
	}
	// Instance functions and redirected output need tagged storage,
	// including literal calls in a cold entry guard.
	if int(h.A) < len(f.CallPlans) && f.CallPlans[h.A].usesInstance() {
		return 0, nil
	}
	if end == 3 {
		fail := f.Code[2]
		if fail.Op != OpPanic || h.D != fail.D || f.Calls[h.A].Scalar.Valid() {
			return 0, nil
		}
		return end, nil
	}
	if int(h.A) >= len(f.CallPlans) {
		return 0, nil
	}
	// Bound the shared argument window even for functions with large frames.
	p := &f.CallPlans[h.A]
	if !p.Origin.External || p.In != 1 || p.Out != 0 || p.Boxed != nil || p.X >= plan.LeafSlots {
		return 0, nil
	}
	if v := f.literalSlot(p.X); v != nil && v.Kind() == vm.TextKind {
		return end, v
	}
	return 0, nil
}

func (f *Function) scalarCode(callers plan.Callers, callbacks bool) plan.Frame {
	// Memo keys and updates require tagged argument windows.
	if f.Memo {
		return plan.Frame{Cause: plan.SlotMemo}
	}
	if len(f.Captures) > 0 {
		return plan.Frame{Cause: plan.SlotCapture}
	}
	for i, k := range f.Params {
		if !k.wordKind() {
			return plan.Frame{Cause: plan.SlotParameter, Index: Reg(i)}
		}
	}
	for i, k := range f.Results {
		if !k.wordKind() {
			return plan.Frame{Cause: plan.SlotResult, Index: Reg(i)}
		}
	}
	start, message := f.entryGuard()

	layout, target := callers.Scan(f.ID, f.Code, start, func(in Instruction) bool {
		switch in.Op {
		case OpYield, OpUnwind:
			return true
		case vm.Host:
			return int(in.A) < len(f.Calls) && f.Calls[in.A].Scalar.Valid()
		}
		return false
	})
	if layout.Cause != 0 {
		return layout
	}
	for _, l := range f.Literals {
		switch l.Val.Kind() {
		case vm.IntKind, vm.FloatKind, vm.BoolKind:
			continue
		case vm.TextKind:
			if start != 0 {
				continue
			}
		}
		return plan.Frame{Cause: plan.SlotLiteral, Index: l.Index}
	}
	// Include hosts skipped by the entry guard, before building their word adapters.
	if callbacks && len(f.Calls) != 0 {
		return plan.Frame{Cause: plan.SlotReentry}
	}
	if target >= 0 {
		f.WordNext = f.Module.code.Funcs[target]
	}
	if message != nil {
		// Only an immutable string is shared. With no results the adapter
		// cannot write into this window, even if the call has side effects.
		h := &f.Calls[f.Code[1].A]
		args := make([]Slot, int(h.X)+1)
		args[h.X] = *message
		invoke := h.Invoke
		h.Scalar = vm.BindWord(func(_ []vm.Word, d, x, y Reg) { invoke(args, d, x, y) })
		return plan.Frame{Guard: plan.LiteralHostEntry}
	}
	if start != 0 {
		return plan.Frame{Guard: plan.PanicEntry}
	}
	return plan.Frame{}
}

func packWord(v *Slot) vm.Word {
	switch v.Kind() {
	case vm.IntKind:
		return vm.IntWord(v.I)
	case vm.FloatKind:
		return vm.FloatWord(v.Float())
	case vm.BoolKind:
		return vm.BoolWord(v.Bool())
	}
	panic("invalid scalar argument")
}

func unpackWord(w vm.Word, k Kind) Slot {
	switch k {
	case Integer:
		return vm.Integer(w.Int())
	case Floating:
		return vm.Number(w.Float())
	case Boolean:
		return vm.Boolean(w.Bool())
	}
	panic("invalid scalar result")
}

// Once a call can select multiple functions, all deeper windows may
// change shape. Keep their capacity, but reset the literal layout.
func (f *Func) initWords(fn *Function, base int) {
	f.state.checkStack(base + fn.Size)
	f.state.Words = slices.Grow(f.state.Words[:base], fn.Size)[:base+fn.Size]
	for j := range fn.Literals {
		l := &fn.Literals[j]
		if l.Val.Kind() != vm.TextKind {
			f.state.Words[base+int(l.Index)] = packWord(&l.Val)
		}
	}
}

func (dst *Value) setWordResults(src []vm.Word, kinds []Kind) {
	switch len(kinds) {
	case 0:
		*dst = Value{}
	case 1:
		*dst = Value{unpackWord(src[0], kinds[0]), kinds[0]}
	default:
		out := make([]Value, len(kinds))
		for j, k := range kinds {
			out[j] = Value{unpackWord(src[j], k), k}
		}
		*dst = Value{Slot{X: out}, Tuple}
	}
}

// Only the failing frame needs tagged slots. A budget cut between the
// host call and panic must retain its result without replaying the call.
func (f *Func) panicSlots(top *Frame) []Slot {
	r := make([]Slot, top.Fn.Size)
	for i, k := range top.Fn.Params {
		r[i] = unpackWord(f.state.Words[top.Base+i], k)
	}
	for _, l := range top.Fn.Literals {
		r[l.Index] = l.Val
	}
	return r
}

// Bind by function ID so adjacent calls can project different expressions.
func (p *Program) planWordLeaf(fn *Function) {
	if p.wordLeaves == nil {
		p.wordLeaves = make([]vm.WordLeaf, len(p.code.Funcs))
	}
	dst := &p.wordLeaves[fn.ID]
	dst.Cost = fn.BodyEnd
	leaf := fn.Leaf
	if len(leaf.Ops) == 1 {
		op := leaf.Ops[0]
		if op.D == leaf.Result && int(op.A) < len(fn.Params) && (!op.Op.HasRegisterB() || int(op.B) < len(fn.Params)) {
			dst.Op, dst.A, dst.B = op.Op, op.A, op.B
			return
		}
	}
	literals := make([]vm.WordLiteral, len(fn.Literals))
	for j := range fn.Literals {
		lit := &fn.Literals[j]
		literals[j] = vm.WordLiteral{Index: lit.Index, Value: packWord(&lit.Val)}
	}
	dst.Body = &vm.WordExpression{Params: Reg(len(fn.Params)), Result: leaf.Result, Ops: leaf.Ops, Literals: literals}
}

//go:noinline
func (f *Func) executeWords(remaining *int, result *Value, parked *bool, poll *vm.Poll) (err error) {
	pc, left := 0, *remaining
	defer func() {
		*remaining = left
		if v := recover(); v != nil {
			f.raiseFault(pc-1, v, false)
		}
	}()
	globals := f.state.Instance.globals
	skip := f.batchHooks(parked)
dispatch:
	for {
		top := f.state.top()
		fn := top.Fn
		if skip.stopBatch(fn, parked, left != *remaining) {
			return ErrBudget
		}
		pc = top.PC
		code := fn.Code
		// Only self-recursion with no other call target can reuse the
		// dispatch loop without rechecking stack room for a projected call.
		recursive := fn.WordNext == fn && parked == nil
		var leaves []vm.WordLeaf
		// A host call can install observers before the next script call.
		if !recursive && len(fn.Calls) == 0 && top.Base+fn.Size+plan.LeafSlots <= MaxSlots &&
			f.state.framesLeft() > 0 && f.canElideCalls() {
			leaves = fn.Module.wordLeaves
		}
		for left > 0 {
			if op := code[pc].Op; op < vm.Extension || op == OpCall && leaves != nil {
				pc = vm.RunWordFrame(code, f.state.Words[top.Base:top.Base+fn.Size], pc, &left, &pc, globals, fn.Calls, poll, leaves)
				if left == 0 {
					break
				}
			}
			left--
			in := code[pc]
			pc++
			a, b, c := in.D, in.A, in.B
			switch in.Op {
			case vm.Host:
				r := f.panicSlots(top)
				fn.invokeHost(f.state.Instance, r, a, b)
				if fn.Calls[b].CheckResults {
					fn.restoreHostResults(f.state.Instance, r[a:], b)
				}
				if poll.Stopped() {
					top.PC = pc
					return ErrBudget
				}
				f.state.Regs = r
			case OpPanic:
				r := f.state.Regs
				f.state.Regs = nil
				if r == nil {
					r = f.panicSlots(top)
				}
				f.raiseFault(pc-1, Value{r[a], immediateKind(b, c)}.boxed(), false)
				continue dispatch
			case OpYield:
				top.PC = pc
				return ErrYield
			case OpCall:
				base := top.Base + fn.Size
				callee := fn.WordNext
				// Only a fixed call target can reuse the child's literal slots.
				if callee == nil || base+callee.Size > len(f.state.Words) {
					callee = fn.Module.code.Funcs[b]
					f.initWords(callee, base)
				}
				start := top.Base + int(c)
				vm.CopyRegisters(f.state.Words[base:], f.state.Words[start:start+len(callee.Params)])
				if p := callee.Leaf; p != nil && f.allowLeaf(callee, left) {
					f.state.Words[top.Base+int(a)] = p.runWords(f.state.Words[base : base+callee.Size])
					left -= int(callee.BodyEnd)
					continue
				}
				top.PC = pc
				f.state.Frames = append(f.state.Frames, Frame{Fn: callee, Base: base, dst: a})
				if !recursive {
					continue dispatch
				}
				top = f.state.top()
				pc = 0
			case OpReturn:
				parent := f.state.pop()
				start := top.Base + int(a)
				values := f.state.Words[start : start+len(fn.Results)]
				if parent == nil {
					result.setWordResults(values, fn.Results)
					return nil
				}
				vm.CopyRegisters(f.state.Words[parent.Base+int(top.dst):], values)
				top = parent
				if !recursive || top.Fn != fn {
					continue dispatch
				}
				pc = top.PC
			case OpUnwind:
				if err := f.popUnwind(top); err != nil {
					return err
				}
				continue dispatch
			default:
				panic("invalid scalar opcode")
			}
		}
		top.PC = pc
		return ErrBudget
	}
}
