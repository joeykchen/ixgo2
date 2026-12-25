package engine

import (
	"fmt"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Check frame-relative operands after linking all target frames.
// Cached bytecode still requires a trusted producer.
func (p *Program) validateImage() error {
	for _, f := range p.code.Funcs {
		if f.Size == 0 || len(f.Code) < 2 || f.Code[len(f.Code)-1].Op != OpUnwind {
			return fmt.Errorf("ixgo2: invalid bytecode frame for %s", f.Name)
		}
		for pc, in := range f.Code {
			if !f.ValidImageInstruction(pc, in) {
				return fmt.Errorf("ixgo2: invalid bytecode %s at pc %d: opcode %d (%d, %d, %d)", f.Name, pc, in.Op, in.D, in.A, in.B)
			}
		}
	}
	return nil
}

func (f *Function) ValidImageInstruction(pc int, in Instruction) bool {
	op := in.Op
	n, globals := f.Size, f.Module.code.GlobalCount
	if op < vm.Extension && op != vm.Host {
		return in.ValidOperands(n, globals, len(f.Code))
	}
	d, a, b := int(in.D), int(in.A), int(in.B)
	if src, full, partial := fixedOperands(op); src != 0 {
		return validRegisterRange(d, max(1, full+partial), n) &&
			(src&readA == 0 || validRegister(a, n)) && (src&readB == 0 || validRegister(b, n))
	}
	da := validRegister(d, n) && validRegister(a, n)
	all := da && validRegister(b, n)
	switch op {
	case vm.Host:
		if !validRegister(a, len(f.CallPlans)) || !f.CallPlans[a].Valid(n, d) {
			return false
		}
		plan := &f.CallPlans[a]
		if plan.Table {
			return pc == 0 && b == 0 && len(f.CallPlans) == 1 && len(f.Captures) == 1 && f.Captures[0].Dst == plan.X &&
				int(plan.X) == len(f.Params) && d == int(plan.X)+1 && validRegisterRange(d, len(f.Results), n)
		}
		return true
	case OpHostCallback:
		return f.validImageCallback(pc, in)
	case OpNativeQuery:
		if f.IsSelectQuery() && (len(f.Code) < 2 || f.Code[1] != (Instruction{Op: OpSelect, A: DynamicSelectMode})) {
			return false
		}
		return pc == 0 && validRegister(d, n) && a == 0 && b == 0 && f.validImageQuery(in.D)
	case OpBuiltin:
		return validRegister(d, n) && validRegister(a, len(f.Operations))
	case OpGlobalAddr, OpLoadStorage:
		return validRegister(d, n) && validRegister(a, globals)
	case OpStoreStorage:
		return validRegister(d, globals) && validRegister(a, n)
	case OpCall, OpDefer, OpGo, OpIndirect, OpDeferIndirect, OpGoIndirect, OpDirectCall:
		return f.validCall(op, d, a, b)
	case OpClosure:
		if !validRegister(a, len(f.Module.code.Funcs)) || !validRegister(d, n) {
			return false
		}
		for _, c := range f.Module.code.Funcs[a].Captures {
			if !validRegister(int(c.Src), n) {
				return false
			}
		}
		return true
	case OpUnwind:
		return pc == len(f.Code)-1 && validRegister(d, pc)
	case OpReturn:
		// A panic-only body may never reserve a tuple for the implicit return.
		return validRegisterRange(d, len(f.Results), n) || d == 0 && pc == int(f.BodyEnd) && pc+2 == len(f.Code)
	case OpLookupPC:
		return validRegisterRange(d, 5, n) && validRegister(a, n)
	case OpMapMake:
		return da && (Kind(in.B) < mapBase || Kind(in.B).ScalarMap())
	case OpMapNext:
		return da && b <= 2 && validRegisterRange(d, b+1, n)
	case OpMapIter:
		return da && b == 0
	case OpCheckReceiver:
		return validRegister(d, n) && b == 0 && (a == 0 || f.MethodWrap && d == 0 && validRegister(a, n))
	case OpMapClear, OpNumGoroutine:
		return validRegister(d, n) && a == 0 && b == 0
	case OpDecodeRune:
		return da && validRegisterRange(b, 2, n)
	case OpSelect:
		if in.A == DynamicSelectMode {
			return d == 0 && b == 0 && pc == 1 && f.IsSelectQuery()
		}
		return validRegister(d, n) && a == 0 && b == 0 && f.validImageSelect(pc, in.D)
	case OpChanMake, OpChanSend, OpChanRecv, OpChanRecvOK, OpChanClose, OpChanLen, OpChanCap:
		return da && (op != OpChanRecvOK || validRegisterRange(d, 2, n)) && slices.Contains(channelElements[:], Kind(in.B))
	case OpSetFinalizer:
		return f.Module.code.Finalizers && validRegister(a, n) && validRegister(b, n)
	case OpHeapObject:
		return f.Module.code.Finalizers && da
	case OpGosched:
		return d == 0 && a == 0 && b == 0
	case OpYield, OpDrain, OpGC, OpGoexit:
		return true
	case OpReflectCall:
		return n >= 2 && d <= 1
	case OpArrayZero:
		k := immediateKind(in.A, in.B)
		return validRegister(d, n) && k.validArray() && !k.RecordArray()
	case OpRecover, OpRangeOpen, OpRangeEnter, OpRangeClose:
		return validRegister(d, n)
	case OpLocalAddr, OpArrayView, OpArrayAddr, OpRangeLeave:
		return da
	case OpCapturePCs, OpSwitchStack, OpResolveMethod, OpChanEqual:
		return all
	}
	// Host adapters and process-local operations have
	// no serialized backing tables in this format.
	return all && op >= OpSequence && sequenceFor(op) != nil
}

func (f *Function) IsSelectQuery() bool {
	if len(f.Literals) != 1 || f.Code[0].Op != OpNativeQuery {
		return false
	}
	run, _ := f.Literals[0].Val.X.(NativeQuery)
	return queries.Targets[queries.Names[run]].Selects
}

func (s *Selection) saveImage() (*bytecode.Select, error) {
	out := &bytecode.Select{Fallback: s.Fallback, Arms: make([]bytecode.SelectArm, len(s.Arms))}
	for j, arm := range s.Arms {
		in, err := saveInstruction(arm.Instruction)
		if err != nil {
			return nil, err
		}
		out.Arms[j] = bytecode.SelectArm{Code: in, Target: arm.PC}
	}
	return out, nil
}

// The image stores only register operands and jump targets. Channels and
// communication values belong to the current frame.
func restoreSelection(v *bytecode.Select) (*Selection, error) {
	s := &Selection{Fallback: v.Fallback, Arms: make([]SelectArm, len(v.Arms))}
	for j, arm := range v.Arms {
		in, err := LinkInstruction(arm.Code)
		if err != nil {
			return nil, err
		}
		s.Arms[j] = SelectArm{in, arm.Target}
	}
	return s, nil
}

func (f *Function) ImageSelection(index Reg) *Selection {
	var s *Selection
	for _, l := range f.Literals {
		if l.Index != index {
			continue
		}
		if s != nil {
			return nil
		}
		s, _ = l.Val.X.(*Selection)
		if s == nil {
			return nil
		}
	}
	return s
}

// The fallback can occur anywhere in source order. Every other target
// follows its predecessor and cannot jump straight to the unwind epilogue.
func (f *Function) validImageSelect(pc int, index Reg) bool {
	s := f.ImageSelection(index)
	end := len(f.Code) - 1
	if s == nil || s.Fallback != 0 && (int(s.Fallback) <= pc || int(s.Fallback) >= end) {
		return false
	}
	for _, arm := range s.Arms {
		if int(arm.PC) <= pc || int(arm.PC) >= end || arm.PC == s.Fallback {
			return false
		}
		if arm.Op != OpChanRecvOK && arm.Op != OpChanSend || !f.ValidImageInstruction(pc, arm.Instruction) {
			return false
		}
		if arm.A == index || arm.D == index || arm.Op == OpChanRecvOK && arm.D+1 == index {
			return false
		}
		pc = int(arm.PC)
	}
	return true
}

type ImageOperation struct {
	Equal     *EqualPlan
	ArrayCast *ArrayCast
	Zero      *RecordZero
	View      *ViewPlan
	Address   *AddressPlan
	Print     *PrintPlan
	Sequence  *SequenceCall
	Bounds    *BoundsCheck
	Shape     *ImageRecord
}

func (o operation) saveImage() (ImageOperation, error) {
	var v ImageOperation
	var shape *RecordShape
	switch c := o.plan.(type) {
	case *AddressPlan:
		v.Address = c
	case *ViewPlan:
		v.View = c
	case *ArrayCast:
		v.ArrayCast = c
	case *EqualPlan:
		v.Equal = c
	case *PrintPlan:
		v.Print = c
	case *BoundsCheck:
		v.Bounds = c
	case *RecordZero:
		v.Zero, shape = c, c.Shape
	case *SequenceCall:
		v.Sequence, shape = c, c.Shape
	default:
		return v, fmt.Errorf("cannot persist local operation")
	}
	if shape != nil {
		rows, err := shape.SaveImage()
		v.Shape = &rows
		return v, err
	}
	return v, nil
}

func (v ImageOperation) Restore(n int) (operation, error) {
	var plan OperationPlan
	var target **RecordShape
	// Consume one variant and its payload. Any nonzero remainder is
	// ambiguous, including a record template on an unrelated operation.
	switch {
	case v.Address != nil:
		plan, v.Address = v.Address, nil
	case v.View != nil:
		plan, v.View = v.View, nil
	case v.ArrayCast != nil:
		plan, v.ArrayCast = v.ArrayCast, nil
	case v.Equal != nil:
		plan, v.Equal = v.Equal, nil
	case v.Print != nil:
		plan, v.Print = v.Print, nil
	case v.Bounds != nil:
		plan, v.Bounds = v.Bounds, nil
	case v.Zero != nil:
		plan, target, v.Zero = v.Zero, &v.Zero.Shape, nil
	case v.Sequence != nil:
		if v.Sequence.Kind.RecordSequence() {
			target = &v.Sequence.Shape
		}
		plan, v.Sequence = v.Sequence, nil
	}
	if v.Shape != nil && target != nil {
		shape, err := v.Shape.Restore()
		if err != nil {
			return operation{}, err
		}
		*target, v.Shape = shape, nil
	}
	if plan == nil || v != (ImageOperation{}) || !plan.valid(n) {
		return operation{}, fmt.Errorf("ixgo2: invalid bytecode operation")
	}
	return MakeOperation(plan), nil
}
