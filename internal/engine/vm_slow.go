package engine

import (
	"unicode/utf8"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type slowAction uint8

const (
	slowContinue slowAction = iota
	slowDispatch
	slowReturn
)

//go:noinline
func (f *Func) execSlow(top *Frame, fn *Function, r, globals []Slot, in Instruction, pc, left *int, inAdapter *bool, parked *bool, poll *vm.Poll) (slowAction, error) {
	a, b, c := in.D, in.A, in.B
	switch in.Op {
	case OpStack:
		r[a].PutInt(f.writeStack(*pc-1, sliceOf[byte](r[b].X), r[c].B))
	case OpCapturePCs:
		r[a].I = f.capturePCs(*pc-1, r[b].I, sliceOf[uintptr](r[c].X))
	case OpLookupPC:
		f.state.Instance.program.lookupPC(uintptr(r[b].I), r[a:])
	case OpSwitchStack:
		top.PC = *pc
		r[a].B = f.switchStack(captureCell(r[b].X), r[c].X)
		if parked != nil {
			*parked = true
		}
		return slowDispatch, nil
	case OpNumGoroutine:
		r[a].PutInt(len(f.tasks()))
	case OpGosched:
		if g := f.state.group; g != nil {
			g.queue.Yield()
			top.PC = *pc
			return slowReturn, nil
		}
	case OpYield:
		top.PC = *pc
		return slowReturn, ErrYield
	case OpExit:
		if f.state.exitMode == returnExit {
			return slowReturn, f.exit(r[a].I)
		}
		f.unwindFrame(top, f.allocPanic(programExit(r[a].I), rawFrame{}), *pc-1)
		return slowDispatch, nil
	case OpGoexit:
		f.unwindFrame(top, nil, *pc-1)
		return slowDispatch, nil
	case OpHeapObject:
		r[a] = Slot{X: &heapObject{cell: r[b], queue: f.state.Instance.finalizers.handle}}
	case OpSetFinalizer:
		f.state.Instance.setFinalizer(r[b], r[c])
	case OpGC:
		if g := f.state.group; g != nil && g.queue.Len() > 1 {
			top.PC, top.pendingGC = *pc, true
			g.queue.Yield()
			return slowReturn, nil
		}
		f.releaseDeadAtGC(*pc)
		if f.collect(poll) {
			top.PC = *pc
			return slowReturn, nil
		}
		if poll.Stopped() {
			top.PC = *pc
			return slowReturn, ErrBudget
		}
	case OpNilRef:
		r[a].B = r[b].X == nil
	case OpCheckReceiver:
		if r[a].X == nil {
			if b != 0 {
				panic(runtimeFault(r[b].Text))
			}
			panic(nilPointerError{})
		}
	case OpResolveMethod:
		r[a], r[b] = r[c].X.(MethodSite).resolve(f.state.Instance, r[b].X)
	case OpAssert, OpAssertOK:
		t := r[c].X.(*DynamicType)
		x := r[b].X
		comma := in.Op == OpAssertOK
		var v Slot
		var ok bool
		if comma && r[c].B { // A record assertion with a discarded value.
			_, ok = f.state.Instance.matchRecord(x, t)
		} else {
			v, ok = t.assert(f.state.Instance, x)
		}
		if comma {
			r[a+1].B = ok
		}
		if !ok && (!comma || f.state.Instance.onPanic != nil) {
			f.failedAssertion(fn, *pc-1, t, x, r[c].Text, comma)
		}
		r[a] = v
	case OpInterfaceEqual:
		r[a].B = interfaceEqual(r[b].X, r[c].X)
	case OpRecover:
		r[a] = Slot{X: f.recoverValue(int(b))}
	case OpPanic:
		v := Value{r[a], immediateKind(b, c)}.boxed()
		f.flushAllCaches()
		f.raiseFault(*pc-1, v, false)
		return slowDispatch, nil
	case OpArrayAddr:
		r[a] = arrayReference(r[b], f.location(r[b], 0))
	case OpLoadStorage:
		r[a] = storage.Read(globals[b])
	case OpStoreStorage:
		storage.Store(&globals[a], r[b])
	case OpArrayZero:
		r[a] = Slot{X: immediateKind(b, c).zeroArray()}
	case OpArrayEqual:
		r[a].B = equalArrays(r[b].X, r[c].X)
	case OpRangeOpen, OpRangeEnter, OpRangeLeave, OpRangeClose:
		f.rangeStep(top, r, in)
	case OpHostCallback:
		*inAdapter = true
		host := r[a].X.(*CallbackHost)
		next := f.runCallback(r, host, b, *pc, left, poll)
		if next == host.returnPC() {
			f.state.Instance.restoreOwners(r[b+1:], host.layout.Out)
		}
		*inAdapter = false
		if poll.Stopped() {
			return slowReturn, ErrBudget
		}
		if next == 0 {
			return slowDispatch, nil
		}
		*pc = next
	case OpNativeQuery:
		r[a].X.(NativeQuery).invoke(f.state.Instance, r)
		if poll.Stopped() {
			return slowReturn, ErrBudget
		}
	case OpReflectCall:
		r[1].B = a != 0
		target := valueAt(r[0]).callTarget(f.state.Instance, r[1].B)
		f.enter(target, nil, r[:2], 0, *pc)
		return slowDispatch, nil
	case OpDirectCall:
		if direct, ok := r[b].X.(DirectInvoker); ok {
			*inAdapter = true
			var entered bool
			if f.inCallback() {
				entered = f.nestedHost(top, r, in, *pc)
			} else {
				direct.call(f, r, a, c)
			}
			*inAdapter = false
			if poll.Stopped() {
				return slowReturn, ErrBudget
			}
			if entered {
				return slowDispatch, nil
			}
			return slowContinue, nil
		}
		env, _ := r[b].X.(*Closure)
		var callee *Function
		var args []Slot
		if env != nil {
			callee = env.Fn
			args = r[int(c) : int(c)+len(callee.Params)]
		}
		f.enter(callee, env, args, a, *pc)
		return slowDispatch, nil
	case OpDefer, OpDeferIndirect, OpGo, OpGoIndirect:
		var callee *Function
		var env *Closure
		if in.Op == OpDefer || in.Op == OpGo {
			callee = fn.Module.code.Funcs[b]
		} else {
			env, _ = r[b].X.(*Closure)
			if env != nil {
				callee = env.Fn
			}
		}
		var args []Slot
		if callee != nil {
			args = r[int(c) : int(c)+len(callee.Params)]
		}
		if in.Op == OpGo || in.Op == OpGoIndirect {
			f.spawn(callee, env, args)
			top.PC = *pc
			return slowReturn, nil
		}
		stack, owner := &f.state.callStack, top
		if fn.RangeCell != 0 {
			loop := loopState(r[fn.RangeCell-1]).owner
			stack, owner = loop.source(f)
		}
		d := f.registerDefer(stack, owner, callee, env, args, a)
		if d.ownsIterator(in) {
			d.kind = iteratorStop
		}
	case OpAcquire:
		r[a] = f.acquire(top, r[b], r[c].B)
	case OpDrain, OpUnwind:
		if d := top.pending; d != nil {
			top.pending = d.previous
			// Only the original arguments count against the defer limit.
			f.state.deferredSlots -= d.argc + 1
			if d.guard != nil {
				d.guard.release()
				f.freeDefer(d)
				*pc--
				break
			}
			fault := top.fault
			d.enter(f, *pc-1)
			child := f.state.top()
			if fault != nil {
				child.history = fault.history
			}
			return slowDispatch, nil
		}
		if in.Op == OpUnwind {
			if stop := f.takeHost(top).prepareStop(); stop != nil {
				// Stopping a parked host runs its Go defers.
				*inAdapter = true
				stop()
				*inAdapter = false
			}
			clear(r)
			if err := f.popUnwind(top); err != nil {
				return slowReturn, err
			}
			return slowDispatch, nil
		}
	case opLenS:
		r[a].I = len(r[b].Text)
	case OpComplex:
		r[a] = ComplexSlot(complex(r[b].F, r[c].F))
	case OpComplex64:
		r[a] = ComplexSlot(complex128(complex64(readComplex(&r[b]))))
	case OpReal:
		r[a].F = r[b].F
	case OpImag:
		r[a].F = imag(readComplex(&r[b]))
	case OpCAdd:
		r[a] = ComplexSlot(readComplex(&r[b]) + readComplex(&r[c]))
	case OpCSub:
		r[a] = ComplexSlot(readComplex(&r[b]) - readComplex(&r[c]))
	case OpCMul:
		r[a] = ComplexSlot(readComplex(&r[b]) * readComplex(&r[c]))
	case OpCDiv:
		r[a] = ComplexSlot(readComplex(&r[b]) / readComplex(&r[c]))
	case OpCNeg:
		r[a] = ComplexSlot(-readComplex(&r[b]))
	case OpCEq:
		r[a].B = readComplex(&r[b]) == readComplex(&r[c])
	case OpCNe:
		r[a].B = readComplex(&r[b]) != readComplex(&r[c])
	case OpFloat32:
		// Direct integer conversion avoids double rounding through float64.
		switch {
		case Kind(c).IsFloat():
			r[a].F = float64(float32(r[b].F))
		case Kind(c).WideUnsigned():
			r[a].F = float64(float32(uint(r[b].I)))
		default:
			r[a].F = float64(float32(r[b].I))
		}
	case OpNarrow:
		r[a].I = narrowInteger(r[b].I, Kind(c))
	case opUDiv:
		r[a].I = int(uint(r[b].I) / uint(r[c].I))
	case opURem:
		r[a].I = int(uint(r[b].I) % uint(r[c].I))
	case opUShr:
		r[a].I = int(uint(r[b].I) >> r[c].I)
	case OpULt:
		r[a].B = uint(r[b].I) < uint(r[c].I)
	case opULe:
		r[a].B = uint(r[b].I) <= uint(r[c].I)
	case OpShiftCount:
		r[a].I = int(min(uint(r[b].I), 64))
	case OpU2F:
		r[a].F = float64(uint(r[b].I))
	case OpF2U:
		r[a].I = int(uint(r[b].F))
	case OpIntegerString:
		r[a].Text = integerString(r[b].I)
	case opStringByte:
		r[a].I = int(r[b].Text[r[c].I])
	case OpStringBytes:
		if len(r[b].Text) > maxByteLength {
			panic("slice length exceeds limit")
		}
		r[a].X = []byte(r[b].Text)
	case OpStringRunes:
		s := r[b].Text
		if len(s) > MaxElements && utf8.RuneCountInString(s) > MaxElements {
			panic("slice length exceeds limit")
		}
		r[a].X = []rune(s)
	case OpBytesString:
		r[a].Text = string(sliceOf[byte](r[b].X))
	case OpRunesString:
		r[a].Text = string(sliceOf[rune](r[b].X))
	case OpDecodeRune:
		ch, width := utf8.DecodeRuneInString(r[b].Text[r[c].I:])
		r[a].I, r[c+1].I = int(ch), width
	case OpSelect:
		plan, operands := selectState(in, r)
		chosen := plan.Choose(f, operands)
		if chosen == 0 {
			top.PC = *pc - 1
			return slowReturn, ErrWouldBlock
		}
		*pc = selectTarget(in, r, chosen, *pc)
	case OpChanEqual:
		r[a].B = sameChannel(r[b].X, r[c].X)
	case OpChanLen, OpChanCap:
		r[a].I = channelSize(r[b].X, in.Op)
	case OpChanMake, OpChanSend, OpChanRecv, OpChanRecvOK, OpChanClose:
		if !f.exchange(r, in) {
			top.PC = *pc - 1
			return slowReturn, ErrWouldBlock
		}
	case OpMapMake:
		r[a] = makeMapStorage(c, r[b].I)
	case OpMapGet, OpMapGetOK:
		var ok bool
		r[a], ok = mapLookup(r[b], r[c])
		if in.Op == OpMapGetOK {
			r[a+1].B = ok
		}
	case OpMapSet:
		mapPut(r[a], r[b], r[c])
	case OpMapDelete:
		mapDelete(r[a], r[b])
	case OpMapClear:
		mapClear(r[a])
	case OpMemoWriteRef:
		// Capture the operand before the store. A fault discards the whole plan.
		f.recordUpdate(fn, *pc, r)
		if p := storage.PlainCell(&r[a], b); p != nil {
			*p = r[c]
		} else {
			f.writeRef(r[a], b, r[c])
		}
	default:
		panic("invalid opcode")
	}
	return slowContinue, nil
}
