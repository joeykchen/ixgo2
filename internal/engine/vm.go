package engine

import (
	"context"
	"runtime"
	"unicode/utf8"

	"github.com/goplus/ixgo2/internal/vm"
)

// Debuggers, hooks and other running tasks can observe intermediate calls.
func (f *Func) canElideCalls() bool {
	return f.state.Instance.elideReady && f.state.group == nil && f.state.Caller == nil
}

// With selective hooks a shortcut may still skip unwatched functions.
// Only the slow path enumerates targets. Recursive summaries require
// canElideCalls because their set of targets is not statically bounded.
func (f *Func) unobserved(calls ...*Function) bool {
	i := f.state.Instance
	if i.debug != nil || i.onPanic != nil || f.state.group != nil || f.state.Caller != nil || i.program.code.Tracker != nil {
		return false
	}
	if h := i.hooks; h != nil {
		for _, fn := range calls {
			if fn != nil && h.watches(fn) {
				return false
			}
		}
	}
	return true
}

// A same-kind scalar move needs only its active word. Storage views
// must be resolved before moving a loaded value into a register.
func moveSlot(dst, src *Slot) {
	if dst.Kind == src.Kind {
		switch src.Kind {
		case vm.IntKind:
			dst.I = src.I
			return
		case vm.FloatKind:
			dst.F = src.F
			return
		case vm.BoolKind:
			dst.B = src.B
			return
		}
	}
	*dst = *src
}

func putFieldAddr(dst *Slot, owner any, field Reg) {
	if dst.Kind == 0 && dst.Text == "" {
		dst.X, dst.I = owner, int(field)
	} else {
		*dst = Slot{X: owner, I: int(field)}
	}
}

func arrayFastElements(dst *Slot, p *Slot, edit bool) bool {
	if p == nil {
		return false
	}
	if !edit && p.Kind != viewKind {
		dst.X = p.X
		return true
	}
	if p.Kind == viewKind {
		switch av := p.X.(type) {
		case ownedArray[int]:
			dst.X = av.data
			return true
		case ownedArray[float64]:
			dst.X = av.data
			return true
		case ownedArray[bool]:
			dst.X = av.data
			return true
		case ownedArray[byte]:
			dst.X = av.data
			return true
		case ownedArray[any]:
			dst.X = av.data
			return true
		case arrayView:
			dst.X = av.elements()
			return true
		}
	}
	return false
}

func (f *Func) pushReuse(top *Frame, callee *Function, env *Closure, args []Slot, base int, dst Reg) bool {
	if !callee.Reusable {
		return false
	}
	var reuseBase, reuseNext int
	var sameEnv bool
	if top.cachedFn == callee {
		sameEnv = top.cachedEnv == env
		top.cachedFn, top.cachedEnv = nil, nil
		reuseBase = base
		reuseNext = base + callee.Size
		if top.cachedFn2 != nil {
			reuseNext = top.cached2Base + top.cachedFn2.Size
		}
	} else if top.cachedFn2 == callee {
		sameEnv = top.cachedEnv2 == env
		reuseBase = top.cached2Base
		reuseNext = reuseBase + callee.Size
		top.cachedFn2, top.cachedEnv2, top.cached2Base = nil, nil, 0
	} else {
		return false
	}
	childRegs := f.state.Regs[reuseBase : reuseBase+callee.Size]
	if len(args) != 0 {
		copyRegisters(childRegs, args)
	}
	if !sameEnv && env != nil {
		for j, cap := range callee.Captures {
			childRegs[cap.Dst] = Slot{X: env.cells[j]}
		}
	}
	for _, z := range callee.resetRegs {
		childRegs[z] = Slot{}
	}
	f.state.Frames = append(f.state.Frames, Frame{Fn: callee, env: env, Base: reuseBase, nextBase: reuseNext, dst: dst})
	return true
}

//go:noinline
func (f *Func) flushFrameCache(fr *Frame) {
	if c := fr.cachedFn; c != nil {
		b := fr.childBase()
		clear(f.state.Regs[b : b+c.Size])
		fr.cachedFn = nil
		fr.cachedEnv = nil
	}
	if c2 := fr.cachedFn2; c2 != nil {
		clear(f.state.Regs[fr.cached2Base : fr.cached2Base+c2.Size])
		fr.cachedFn2 = nil
		fr.cachedEnv2 = nil
		fr.cached2Base = 0
	}
}

func (f *Func) flushTopCache() {
	if len(f.state.Frames) == 0 {
		return
	}
	top := &f.state.Frames[len(f.state.Frames)-1]
	if top.cachedFn != nil || top.cachedFn2 != nil {
		f.flushFrameCache(top)
	}
}

func (f *Func) flushAllCaches() {
	for i := range f.state.Frames {
		fr := &f.state.Frames[i]
		if fr.cachedFn != nil || fr.cachedFn2 != nil {
			f.flushFrameCache(fr)
		}
	}
}

// Keep registers, code and PC in locals. Save a continuation only at function
// boundaries and when handing control back to the caller.
func (f *Func) run(ctx context.Context) (result Value, err error) {
	if q := f.state.Instance.finalizers; q != nil {
		outer := q.active
		q.active = f
		defer func() {
			q.active = outer
			if f.state.group == nil && len(f.state.Frames) == 0 {
				f.state.owners = nil
			}
		}()
	}
	returned := false
	defer func() {
		// A host can terminate its goroutine with runtime.Goexit. No
		// recoverable panic reaches the VM and no caller can resume it.
		if !returned {
			f.discard()
		}
	}()
	if PendingState(f) && !f.state.Instance.interrupt.Stopped() {
		f.resumeState()
	}
	result, err = f.runContext(ctx, f.Budget)
	returned = true
	if f.state.Instance.interrupt.Stopped() && (err == nil || err == ErrBudget || err == ErrYield || err == ErrWouldBlock) {
		f.discard()
		return f.abortedResult(), nil
	}
	if err == ErrBudget && PendingState(f) {
		f.suspendState()
	}
	if s := f.state.Entry.Module.code.Exports; s != nil && err == nil {
		s.annotate(&result, f.state.Entry)
	}
	return result, err
}

// Dynamic results retain their arity. Typed Go adapters turn empty
// slots into the zero values of their declared result types.
func (f *Func) abortedResult() Value {
	switch n := len(f.state.Entry.Results); n {
	case 0:
		return Value{}
	case 1:
		return Any(nil)
	default:
		return Value{Slot{X: make([]Value, n)}, Tuple}
	}
}

func (f *Func) runSlice(left *int) (result Value, err error) {
	if q := f.state.Instance.finalizers; q != nil {
		q.schedule(f)
	}
	for f.state.group == nil {
		err = f.execute(left, &result)
		if err != nil || len(f.state.Frames) == 0 {
			return result, err
		}
	}
	return f.state.group.run(f, left)
}

type slowAction uint8

const (
	slowContinue slowAction = iota
	slowDispatch
	slowReturn
)

// Restore the interpreter loop after a fault without recursing in Go or
// refreshing the caller's budget. All active frames must run their defers.
// A non-nil parked requests a stop at the next frame boundary. A coroutine
// switch parks the frame instead of leaving it.
func ExecuteBatch(f *Func, remaining *int, result *Value, parked *bool) (err error) {
	if f.state.Words != nil {
		return f.executeWords(remaining, result, parked)
	}
	pc, left := 0, *remaining
	var inAdapter bool
	var active *hostLeaf
	defer func() {
		*remaining = left
		if f.state.inHostScratch {
			clear(f.state.hostScratch[4:])
			f.state.inHostScratch = false
		}
		f.flushAllCaches()
		if v := recover(); v != nil {
			if active != nil {
				*remaining += active.restore(f, pc)
			}
			f.raiseFault(pc-1, v, inAdapter)
		}
	}()
	globals := f.state.Instance.globals
	// Only an observed frame needs to return to the observer on exit.
	// Batch unselected calls until reaching a watched frame or switching stacks.
	var skip *funcHooks
	if parked != nil && !f.state.Frames[len(f.state.Frames)-1].observed {
		skip = f.state.Instance.hooks
	}
dispatch:
	for {
		top := &f.state.Frames[len(f.state.Frames)-1]
		fn := top.Fn
		if parked != nil && left != *remaining && (*parked || skip == nil || skip.watches(fn)) {
			return ErrBudget
		}
		pc = top.PC
		code := fn.ExecutionCode()
		r := f.state.Regs[top.Base : top.Base+fn.Size]
		base := top.childBase()
		room := len(f.state.Regs) - base
		for left > 0 {
			in := code[pc]
			pc++
			left--
		runOp:
			var chain *hostChain
			a, b, c := in.D, in.A, in.B
			switch in.Op {
			case vm.Move:
				if c != 0 && left > 0 {
					b, pc, left = c-1, pc+1, left-1
				}
				moveSlot(&r[a], &r[b])
			case vm.CopyInt:
				if c != 0 && left > 0 {
					b, pc, left = c-1, pc+1, left-1
				}
				putIntSlot(&r[a], r[b].I)
			case vm.CopyFloat:
				if c != 0 && left > 0 {
					b, pc, left = c-1, pc+1, left-1
				}
				putFloatSlot(&r[a], r[b].F)
			case vm.CopyBool:
				if c != 0 && left > 0 {
					b, pc, left = c-1, pc+1, left-1
				}
				putBoolSlot(&r[a], r[b].B)
			case vm.IAddImm:
				putIntSlot(&r[a], r[b].I+vm.Immediate(c))
			case vm.IAdd:
				putIntSlot(&r[a], r[b].I+r[c].I)
			case vm.ISub:
				putIntSlot(&r[a], r[b].I-r[c].I)
			case vm.IMul:
				putIntSlot(&r[a], r[b].I*r[c].I)
			case vm.FAdd:
				putFloatSlot(&r[a], r[b].F+r[c].F)
			case vm.FSub:
				putFloatSlot(&r[a], r[b].F-r[c].F)
			case vm.FMul:
				putFloatSlot(&r[a], r[b].F*r[c].F)
			case vm.FDiv:
				putFloatSlot(&r[a], r[b].F/r[c].F)
			case vm.I2F:
				putFloatSlot(&r[a], float64(r[b].I))
			case vm.F2I:
				putIntSlot(&r[a], int(r[b].F))
			case vm.INeg:
				putIntSlot(&r[a], -r[b].I)
			case vm.FNeg:
				putFloatSlot(&r[a], -r[b].F)
			case vm.Jump:
				pc = int(a)
			case vm.True:
				if r[b].B {
					pc = int(a)
				}
			case vm.False:
				if !r[b].B {
					pc = int(a)
				}
			case vm.JumpIEqImm:
				if r[b].I == vm.Immediate(c) {
					pc = int(a)
				}
			case vm.JumpIEq:
				if r[b].I == r[c].I {
					pc = int(a)
				}
			case vm.JumpINeImm:
				if r[b].I != vm.Immediate(c) {
					pc = int(a)
				}
			case vm.JumpINe:
				if r[b].I != r[c].I {
					pc = int(a)
				}
			case vm.JumpILtImm:
				if r[b].I < vm.Immediate(c) {
					pc = int(a)
				}
			case vm.JumpILt:
				if r[b].I < r[c].I {
					pc = int(a)
				}
			case vm.JumpIGeImm:
				if r[b].I >= vm.Immediate(c) {
					pc = int(a)
				}
			case vm.JumpIGe:
				if r[b].I >= r[c].I {
					pc = int(a)
				}
			case vm.JumpFLt:
				if r[b].F < r[c].F {
					pc = int(a)
				}
			case vm.JumpFNotLt:
				if !(r[b].F < r[c].F) {
					pc = int(a)
				}
			case vm.JumpFLe:
				if r[b].F <= r[c].F {
					pc = int(a)
				}
			case vm.JumpFNotLe:
				if !(r[b].F <= r[c].F) {
					pc = int(a)
				}
			case vm.IEq:
				putBoolSlot(&r[a], r[b].I == r[c].I)
			case vm.INe:
				putBoolSlot(&r[a], r[b].I != r[c].I)
			case vm.ILt:
				putBoolSlot(&r[a], r[b].I < r[c].I)
			case vm.ILe:
				putBoolSlot(&r[a], r[b].I <= r[c].I)
			case vm.IGt:
				putBoolSlot(&r[a], r[b].I > r[c].I)
			case vm.IGe:
				putBoolSlot(&r[a], r[b].I >= r[c].I)
			case vm.Not:
				putBoolSlot(&r[a], !r[b].B)
			case vm.NextImm:
				r[b].I++
				if r[b].I < vm.Immediate(c) {
					pc = int(a)
				}
			case vm.Next:
				r[b].I++
				if r[b].I < r[c].I {
					pc = int(a)
				}
			case vm.Zero:
				r[a] = Slot{}
			case OpDirectHost:
				hc := &fn.hostCalls[b]
				hc.invoke(CallFrame{regs: r, site: hc.site, layout: hc.layout})
				if f.state.Instance.interrupt.Stopped() {
					top.PC = pc
					left = 0
					return ErrBudget
				}
			case vm.Host:
				h := &fn.Calls[b]
				h.Invoke(r, a, h.X, h.Y)
				if f.state.Instance.interrupt.Stopped() {
					top.PC = pc
					left = 0
					return ErrBudget
				}
			case vm.LoadInt:
				putIntSlot(&r[a], globals[b].I)
			case vm.LoadFloat:
				putFloatSlot(&r[a], globals[b].F)
			case vm.LoadBool:
				putBoolSlot(&r[a], globals[b].B)
			case vm.Load:
				r[a] = globals[b]
			case vm.StoreInt:
				globals[a].I = r[b].I
			case vm.StoreFloat:
				globals[a].F = r[b].F
			case vm.StoreBool:
				globals[a].B = r[b].B
			case vm.Store:
				globals[a] = r[b]
			case opLenI:
				r[a].I = len(sliceOf[int](r[b].X))
			case opGetI:
				r[a].I = sliceOf[int](r[b].X)[r[c].I]
			case opSetI:
				sliceOf[int](r[a].X)[r[b].I] = r[c].I
			case opLenF:
				r[a].I = len(sliceOf[float64](r[b].X))
			case opGetF:
				r[a].F = sliceOf[float64](r[b].X)[r[c].I]
			case opSetF:
				sliceOf[float64](r[a].X)[r[b].I] = r[c].F
			case opLenAny:
				r[a].I = len(sliceOf[any](r[b].X))
			case opGetAny:
				r[a].X = sliceOf[any](r[b].X)[r[c].I]
			case opSetAny:
				sliceOf[any](r[a].X)[r[b].I] = r[c].X
			case opLenBool:
				r[a].I = len(sliceOf[bool](r[b].X))
			case opGetBool:
				r[a].B = sliceOf[bool](r[b].X)[r[c].I]
			case opSetBool:
				sliceOf[bool](r[a].X)[r[b].I] = r[c].B
			case opLenByte:
				r[a].I = len(sliceOf[byte](r[b].X))
			case opGetByte:
				r[a].I = int(sliceOf[byte](r[b].X)[r[c].I])
			case opSetByte:
				sliceOf[byte](r[a].X)[r[b].I] = byte(r[c].I)
			case OpArrayRead:
				if !arrayFastElements(&r[a], scriptCell(&r[b], c), false) {
					r[a] = Slot{X: arrayElements(f.location(r[b], c), OpArrayRead)}
				}
			case OpArrayEdit:
				if !arrayFastElements(&r[a], scriptCell(&r[b], c), true) {
					r[a] = Slot{X: arrayElements(f.location(r[b], c), OpArrayEdit)}
				}
			case OpBox:
				v := r[b]
				r[a] = Slot{X: &v}
			case OpReadCell:
				src := r[b].X.(*Slot)
				if src.Kind == viewKind {
					loadStorage(&r[a], src)
				} else {
					moveSlot(&r[a], src)
				}
			case OpWriteCell:
				storeStorage(r[a].X.(*Slot), r[b])
			case OpClosure:
				child := fn.Module.code.Funcs[b]
				cl := &Closure{Fn: child}
				if n := len(child.Captures); n <= len(cl.inline) {
					cl.cells = cl.inline[:n]
				} else {
					cl.cells = make([]*Slot, n)
				}
				for j, capture := range child.Captures {
					cl.cells[j] = r[capture.Src].X.(*Slot)
				}
				r[a] = Slot{X: cl}
			case OpInterfaceBox:
				t := r[c].X.(*DynamicType)
				if t.Native && r[b].X == nil {
					r[a] = f.boxNativeScalar(t, r[b])
				} else if a == b && t.Kind == Structure {
					r[a] = Slot{X: &scriptBox{f.state.Instance, t, r[b]}}
				} else {
					r[a] = t.box(f.state.Instance, r[b])
				}
			case OpGuardCall:
				gc := &fn.guardCalls[a]
				if gc.guard.canSkip(f, gc.callee, base, left-gc.moves, &r[gc.recv]) {
					left -= gc.moves + gc.guard.cost
					pc = gc.next
					continue
				}
				in = fn.Code[pc-1]
				goto runOp
			case OpHostChain:
				link := &fn.chains[a]
				if !link.fits(left, room, len(f.state.Frames)) || !f.canElideCalls() && !link.unobserved(f) ||
					link.setter != nil && !link.setter.canRunFast(&r[link.setterRecv]) {
					in = fn.Code[pc-1]
					goto runOp
				}
				if link.first != nil {
					// A fault or abort in the producer must leave the consumer uncharged.
					chain, active = link, link.first
					left -= active.cost
					a = b
				} else {
					left -= link.cost
					pc, active = link.next, &link.last
					a, c = link.lastDst, 0
				}
				goto invokeHost
			case OpCall:
				callee := fn.Module.code.Funcs[b]
				switch callee.FastKind {
				case fastScope:
					if callee.canSkipScope(f, &r[c], len(f.state.Frames)+1, base+callee.Size) {
						continue
					}
				case fastGuardExit:
					if g := callee.GuardExit; g.canSkip(f, callee, base, left, &r[c]) {
						left -= g.cost
						continue
					}
				}
				if len(f.state.Frames) < MaxCallFrames && callee.Size <= room {
					fast := f.canElideCalls()
					switch callee.FastKind {
					case FastLeaf:
						if p := callee.Leaf; int(callee.BodyEnd) <= left && (fast || f.unobserved(callee)) {
							if p.deref {
								if v := borrowCell(&r[c], p.Result); v != nil {
									r[a] = *v
									left -= 2
									continue
								}
							} else if p.Guard != nil {
								r[a] = p.guardedField(f.state.Instance, r[c], &left)
								continue
							} else {
								f.flushTopCache()
								args := r[int(c) : int(c)+len(callee.Params)]
								r[a] = p.run(callee, f.state.Regs[base:base+callee.Size], args)
								left -= int(callee.BodyEnd)
								continue
							}
						}
					case fastSetter:
						if s := callee.setter; s.fits(left, room, len(f.state.Frames)) &&
							(fast || f.unobserved(callee, s.guardFn)) && s.run(f, &r[c], r[c+1], &left, false) {
							continue
						}
					case fastHostLeaf:
						if p := callee.HostLeaf; p.fits(left, room, len(f.state.Frames)) &&
							(fast || f.unobserved(callee, p.target, p.guardFn)) {
							left -= p.cost
							if p.target == nil {
								continue
							}
							active = p
							goto invokeHost
						}
					}
					args := r[int(c) : int(c)+len(callee.Params)]
					top.PC = pc
					if parked != nil || !f.pushReuse(top, callee, nil, args, base, a) {
						f.pushFresh(top, callee, nil, args, base, a)
					}
				} else {
					f.flushTopCache()
					f.enter(callee, nil, r[int(c):int(c)+len(callee.Params)], a, pc)
				}
				continue dispatch
			case OpIndirect:
				env, _ := r[b].X.(*Closure)
				if env != nil {
					callee := env.Fn
					if len(env.cells) == 0 && callee.FastKind == fastHostLeaf {
						// A panic must be able to restore the skipped frame. Only
						// direct calls carry the function ID of a forwarding wrapper.
						if p := callee.HostLeaf; p.mode == adapterVoid && p.forward == 0 && p.fits(left, room, len(f.state.Frames)) &&
							(f.canElideCalls() || f.unobserved(callee, p.target)) {
							left -= p.cost
							active = p
							goto invokeHost
						}
					}
					args := r[int(c) : int(c)+len(callee.Params)]
					if len(f.state.Frames) < MaxCallFrames && callee.Size <= room && parked == nil {
						top.PC = pc
						if !f.pushReuse(top, callee, env, args, base, a) {
							f.pushFresh(top, callee, env, args, base, a)
						}
						continue dispatch
					}
					f.flushTopCache()
					f.enter(callee, env, args, a, pc)
					continue dispatch
				}
				f.flushTopCache()
				f.enter(nil, nil, nil, a, pc)
				continue dispatch
			case OpReturn:
				if top.cachedFn != nil || top.cachedFn2 != nil {
					f.flushFrameCache(top)
				}
				childBase := top.Base
				childEnv := top.env
				top.history = nil
				top.env = nil
				results := r[int(a) : int(a)+len(fn.Results)]
				f.state.Frames = f.state.Frames[:len(f.state.Frames)-1]
				if len(f.state.Frames) == 0 {
					if f.state.Caller != nil {
						f.endStack()
						continue dispatch
					}
					if result != nil {
						*result, err = f.state.Instance.returnValue(results, fn.Results)
					}
					clear(r)
					return err
				}
				parent := &f.state.Frames[len(f.state.Frames)-1]
				if len(results) != 0 {
					dst := parent.Base + int(top.dst)
					copyRegisters(f.state.Regs[dst:], results)
				}
				if fn.Reusable && parked == nil {
					pbase := parent.childBase()
					if childBase == pbase && (parent.cachedFn2 == nil || parent.cached2Base == childBase+fn.Size) {
						parent.cachedFn = fn
						parent.cachedEnv = childEnv
						continue dispatch
					}
					if parent.cachedFn != nil && childBase == pbase+parent.cachedFn.Size {
						parent.cachedFn2 = fn
						parent.cachedEnv2 = childEnv
						parent.cached2Base = childBase
						continue dispatch
					}
				}
				clear(r)
				continue dispatch
			case OpFieldAddr:
				owner := r[b].X
				var p *Slot
				if r[b].I != 0 {
					owner = fieldOwner{owner, r[b].I}
				} else if p, _ = owner.(*Slot); p == nil {
					_ = f.location(r[b], 0).X
				}
				putFieldAddr(&r[a], owner, c)
				// Reuse the record only for fields of the same untouched
				// pointer. Offset zero reads the whole record, as in (&p.X, *p).
				if p == nil || a == b {
					continue
				}
				rec, ok := p.X.(Fields)
				if !ok {
					continue
				}
				for left > 0 {
					next := code[pc]
					if next.A != b || next.B == 0 || next.D == b ||
						(next.Op != OpReadRef && next.Op != OpFieldAddr) {
						break
					}
					pc++
					left--
					if next.Op == OpFieldAddr {
						putFieldAddr(&r[next.D], owner, next.B)
					} else if src := &rec[next.B-1]; src.Kind == viewKind {
						loadStorage(&r[next.D], src)
					} else {
						moveSlot(&r[next.D], src)
					}
				}
			case OpReadRef:
				if p := borrowCell(&r[b], c); p != nil {
					moveSlot(&r[a], p)
				} else {
					r[a] = f.readRef(r[b], c)
				}
			case OpWriteRef:
				if p := plainCell(&r[a], b); p != nil {
					moveSlot(p, &r[c])
				} else {
					f.writeRef(r[a], b, r[c])
				}
			case OpNewRecord:
				r[a].X = r[b].X.(*RecordShape).Zero.clone()
			case OpCopyRecord:
				if next := code[pc]; next.Op == OpCall && next.B == a && a != b {
					callee := fn.Module.code.Funcs[next.A]
					if p := callee.Leaf; p != nil && p.Borrow && callee.Size <= room && f.allowLeaf(callee, left-1) {
						f.flushTopCache()
						r[next.D] = p.run(callee, f.state.Regs[base:base+callee.Size], r[int(b):int(b)+1])
						left -= 1 + int(callee.BodyEnd)
						pc++
						continue
					}
				}
				r[a].X = r[b].X.(Fields).clone()
			case OpInitField:
				v := r[c]
				if child, ok := v.X.(Fields); ok {
					v.X = child.clone()
				}
				r[a].X.(Fields)[b] = v
			case OpGetField:
				loadStorage(&r[a], &r[b].X.(Fields)[c])
			case OpPointerEqual:
				r[a].B = pointerKey(r[b]) == pointerKey(r[c])
			case OpLocalAddr:
				r[a] = Slot{I: -1 - top.Base - int(b)}
			case OpGlobalAddr:
				r[a] = Slot{X: &globals[b]}
			default:
				if in.Op < vm.Extension {
					pc--
					left++
					pc = vm.RunValues(code, r, pc, &left, &pc, globals, fn.Calls, &f.state.Instance.interrupt)
					continue
				}
				f.flushTopCache()
				action, slowErr := f.execSlow(top, fn, r, globals, in, &pc, &left, &inAdapter, result, parked)
				if action == slowReturn {
					return slowErr
				}
				if action == slowDispatch {
					continue dispatch
				}
			}
			continue

		invokeHost:
			// Direct and indirect calls and both halves of a chain enter here.
			// a is the result register and c starts the argument window.
			top.PC = pc
			switch active.mode {
			case adapterPair:
				pair := &active.pair
				x := &r[c+pair.x]
				if pair.pc != 0 {
					pc = int(pair.pc)
					x = borrowCell(x, pair.field)
				}
				if x != nil {
					pc = active.hostPC
					pair.call(&r[a], x, &r[c+pair.y])
				} else {
					active.invoke(f, base, r[c:], r, a, &pc, &left)
				}
			case adapterVoid:
				pc = active.hostPC
				inAdapter = true
				active.Bound.voidFn()
				inAdapter = false
			default:
				active.invoke(f, base, r[c:], r, a, &pc, &left)
			}
			active = nil
			pc = top.PC
			if f.state.Instance.interrupt.Stopped() {
				return ErrBudget
			}
			if chain != nil {
				if chain.setter != nil {
					left -= chain.next - pc
					pc = chain.next
					chain.setter.run(f, &r[chain.setterRecv], r[chain.setterVal], &left, true)
					continue
				}
				left -= chain.cost - chain.first.cost
				pc, active = chain.next, &chain.last
				a, c = chain.lastDst, 0
				chain = nil
				goto invokeHost
			}
		}
		top.PC = pc
		return ErrBudget
	}
}

//go:noinline
func (f *Func) pushFresh(top *Frame, callee *Function, env *Closure, args []Slot, base int, dst Reg) {
	targetBase := base
	if top.cachedFn != nil && top.cachedFn2 == nil && callee != top.cachedFn && callee.Reusable {
		if b2 := base + top.cachedFn.Size; b2+callee.Size <= len(f.state.Regs) {
			targetBase = b2
		}
	}
	if targetBase == base && (top.cachedFn != nil || top.cachedFn2 != nil) {
		f.flushFrameCache(top)
	}
	if len(args) != 0 {
		copyRegisters(f.state.Regs[targetBase:], args)
	}
	f.state.Push(callee, targetBase, dst)
	if env != nil {
		f.state.Frames[len(f.state.Frames)-1].env = env
		if len(env.cells) != 0 {
			childRegs := f.state.Regs[targetBase : targetBase+callee.Size]
			for j, cap := range callee.Captures {
				childRegs[cap.Dst] = Slot{X: env.cells[j]}
			}
		}
	}
}

//go:noinline
func (f *Func) execSlow(top *Frame, fn *Function, r, globals []Slot, in Instruction, pc, left *int, inAdapter *bool, result *Value, parked *bool) (slowAction, error) {
	a, b, c := in.D, in.A, in.B
	switch in.Op {
	case OpCapturePCs:
		r[a].I = f.capturePCs(*pc-1, r[b].I, sliceOf[uintptr](r[c].X))
	case OpLookupPC:
		f.state.Instance.program.lookupPC(uintptr(r[b].I), r[a:])
	case OpSwitchStack:
		top.PC = *pc
		r[a].B = f.switchStack(r[b].X.(*Slot), r[c].X)
		if parked != nil {
			*parked = true
		}
		return slowDispatch, nil
	case OpYield:
		top.PC = *pc
		return slowReturn, ErrYield
	case OpExit:
		if f.state.exitMode == returnExit {
			return slowReturn, f.exit(r[a].I)
		}
		f.unwindFrame(top, f.allocPanic(programExit(r[a].I), rawFrame{}), *pc-1)
		return slowDispatch, nil
	case opGoexit:
		f.unwindFrame(top, nil, *pc-1)
		return slowDispatch, nil
	case OpHeapObject:
		r[a] = Slot{X: &heapObject{cell: r[b], queue: f.state.Instance.finalizers.handle}}
	case OpSetFinalizer:
		f.state.Instance.setFinalizer(r[b], r[c])
	case OpGC:
		runtime.GC()
		if q := f.state.Instance.finalizers; q != nil {
			runtime.Gosched()
			if q.schedule(f) {
				top.PC = *pc
				return slowReturn, nil
			}
		}
	case OpNilRef:
		r[a].B = r[b].X == nil
	case OpCheckReceiver:
		if r[a].X == nil {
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
	case OpArrayView:
		f.state.Instance.finalizers.borrow(r[b], c)
		r[a] = Slot{X: arrayElements(f.location(r[b], c), in.Op)}
	case OpArrayAddr:
		r[a] = arrayReference(r[b], f.location(r[b], 0))
	case OpLoadStorage:
		r[a] = readStorage(globals[b])
	case OpStoreStorage:
		storeStorage(&globals[a], r[b])
	case OpArrayZero:
		r[a] = Slot{X: immediateKind(b, c).zeroArray()}
	case OpArrayEqual:
		r[a].B = equalArrays(r[b].X, r[c].X)
	case OpRangeOpen, OpRangeEnter, OpRangeLeave, OpRangeClose:
		f.rangeStep(top, r, in)
	case OpHostCallback:
		*inAdapter = true
		more := f.runCallback(r, r[a].X.(*CallbackHost), b, *pc)
		*inAdapter = false
		if f.state.Instance.interrupt.Stopped() {
			return slowReturn, ErrBudget
		}
		if more {
			return slowDispatch, nil
		}
		*pc++ // skip the loop back to the parked host
	case OpNativeQuery:
		(*r[a].X.(*NativeQueryFunc))(f.state.Instance, r)
		if f.state.Instance.interrupt.Stopped() {
			return slowReturn, ErrBudget
		}
	case OpReflectCall:
		r[1].B = a != 0
		target := valueAt(r[0]).callTarget(f.state.Instance, r[1].B)
		f.enter(target, nil, r[:2], 0, *pc)
		return slowDispatch, nil
	case OpMemoCall:
		callee := fn.Module.code.Funcs[b]
		args := r[int(c) : int(c)+len(callee.Params)]
		if MemoCall(f, callee, args, r[a:]) {
			return slowContinue, nil
		}
		f.enter(callee, nil, args, a, *pc)
		return slowDispatch, nil
	case OpDirectCall:
		if direct, ok := r[b].X.(DirectInvoker); ok {
			*inAdapter = true
			direct.call(f, r, a, c)
			*inAdapter = false
			if f.state.Instance.interrupt.Stopped() {
				return slowReturn, ErrBudget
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
		if stack.deferredSlots+len(args)+1 > MaxSlots {
			panic("deferred call limit exceeded")
		}
		owner.pending = f.allocDefer(owner.pending, callee, env, args, a)
		stack.deferredSlots += len(args) + 1
	case OpDrain, OpUnwind:
		if d := top.pending; d != nil {
			top.pending = d.previous
			f.state.deferredSlots -= len(d.args) + 1
			fault := top.fault
			f.enter(d.fn, d.env, d.args, d.dst, *pc-1)
			f.freeDefer(d)
			child := &f.state.Frames[len(f.state.Frames)-1]
			child.deferred = true
			if fault != nil {
				child.history = fault.history
			}
			return slowDispatch, nil
		}
		if in.Op == OpUnwind {
			if stop := top.takeCallbackStop(f.state.Regs); stop != nil {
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
	case OpMemoReturn:
		f.memoReturn(fn, r[int(a):int(a)+len(fn.Results)])
		top.history = nil
		top.env = nil
		results := r[int(a) : int(a)+len(fn.Results)]
		f.state.Frames = f.state.Frames[:len(f.state.Frames)-1]
		if len(f.state.Frames) == 0 {
			if f.state.Caller != nil {
				f.endStack()
				return slowDispatch, nil
			}
			var err error
			if result != nil {
				*result, err = f.state.Instance.returnValue(results, fn.Results)
			}
			clear(r)
			return slowReturn, err
		}
		if len(results) != 0 {
			dst := f.state.Frames[len(f.state.Frames)-1].Base + int(top.dst)
			copyRegisters(f.state.Regs[dst:], results)
		}
		clear(r)
		return slowDispatch, nil
	case OpBuiltin:
		fn.Operations[b].run(r)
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
	case opMakeI, opMakeF, opMakeByte, opMakeRune, opMakeBool, opMakeString, opMakeAny:
		n, capacity := r[b].I, r[c].I
		if capacity > SliceLimit(in.Op == opMakeByte) {
			panic("slice capacity exceeds limit")
		}
		switch in.Op {
		case opMakeI:
			r[a].X = make([]int, n, capacity)
		case opMakeF:
			r[a].X = make([]float64, n, capacity)
		case opMakeByte:
			r[a].X = make([]byte, n, capacity)
		case opMakeRune:
			r[a].X = make([]rune, n, capacity)
		case opMakeBool:
			r[a].X = make([]bool, n, capacity)
		case opMakeString:
			r[a].X = make([]string, n, capacity)
		case opMakeAny:
			r[a].X = make([]any, n, capacity)
		}
	case opCapI:
		r[a].I = cap(sliceOf[int](r[b].X))
	case opNilI:
		r[a].B = sliceOf[int](r[b].X) == nil
	case opAppendI:
		r[a].X = appendSlice(r[b].X, r[c].I)
	case opCapF:
		r[a].I = cap(sliceOf[float64](r[b].X))
	case opNilF:
		r[a].B = sliceOf[float64](r[b].X) == nil
	case opAppendF:
		r[a].X = appendSlice(r[b].X, r[c].F)
	case opCapByte:
		r[a].I = cap(sliceOf[byte](r[b].X))
	case opNilByte:
		r[a].B = sliceOf[byte](r[b].X) == nil
	case opAppendByte:
		r[a].X = appendSlice(r[b].X, byte(r[c].I))
	case opLenRune:
		r[a].I = len(sliceOf[rune](r[b].X))
	case opCapRune:
		r[a].I = cap(sliceOf[rune](r[b].X))
	case opGetRune:
		r[a].I = int(sliceOf[rune](r[b].X)[r[c].I])
	case opSetRune:
		sliceOf[rune](r[a].X)[r[b].I] = rune(r[c].I)
	case opNilRune:
		r[a].B = sliceOf[rune](r[b].X) == nil
	case opAppendRune:
		r[a].X = appendSlice(r[b].X, rune(r[c].I))
	case opCapBool:
		r[a].I = cap(sliceOf[bool](r[b].X))
	case opNilBool:
		r[a].B = sliceOf[bool](r[b].X) == nil
	case opAppendBool:
		r[a].X = appendSlice(r[b].X, r[c].B)
	case opLenString:
		r[a].I = len(sliceOf[string](r[b].X))
	case opCapString:
		r[a].I = cap(sliceOf[string](r[b].X))
	case opGetString:
		r[a].Text = sliceOf[string](r[b].X)[r[c].I]
	case opSetString:
		sliceOf[string](r[a].X)[r[b].I] = r[c].Text
	case opNilString:
		r[a].B = sliceOf[string](r[b].X) == nil
	case opAppendString:
		r[a].X = appendSlice(r[b].X, r[c].Text)
	case OpSelect:
		plan, operands := selectState(in, r)
		chosen := plan.Choose(f, operands)
		if chosen == 0 {
			top.PC = *pc - 1
			return slowReturn, ErrWouldBlock
		}
		*pc = selectTarget(in, r, chosen, *pc)
	case opCapAny:
		r[a].I = cap(sliceOf[any](r[b].X))
	case opNilAny:
		r[a].B = sliceOf[any](r[b].X) == nil
	case opAppendAny:
		r[a].X = appendSlice(r[b].X, r[c].X)
	case OpChanEqual:
		r[a].B = sameChannel(r[b].X, r[c].X)
	case OpChanMake, OpChanSend, OpChanRecv, OpChanRecvOK, OpChanClose, OpChanLen, OpChanCap:
		if !f.exchange(r, in) {
			top.PC = *pc - 1
			return slowReturn, ErrWouldBlock
		}
	case OpMapMake:
		r[a] = makeMapStorage(c, r[b].I)
	case OpMapGet, OpMapGetOK:
		var ok bool
		if Kind(r[b].I).IsMap() {
			r[a], ok = r[b].X.(liveMap).lookup(r[c])
		} else {
			var value Slot
			value, ok = entries(r[b].X)[mapKey(r[b].I, r[c])]
			_, r[a] = mapValue(value)
		}
		if in.Op == OpMapGetOK {
			r[a+1].B = ok
		}
	case OpMapSet:
		if Kind(r[a].I).IsMap() {
			r[a].X.(liveMap).put(r[b], r[c])
		} else {
			entries(r[a].X).put(r[a].I, r[b], r[c])
		}
	case OpMapDelete:
		if Kind(r[a].I).IsMap() {
			r[a].X.(liveMap).remove(r[b])
		} else {
			delete(entries(r[a].X), mapKey(r[a].I, r[b]))
		}
	case OpMapIter:
		r[a] = mapIterator(r[b])
	case OpMapNext:
		mapNext(r[b], r[a:a+1+c])
	case OpMapClear:
		if Kind(r[a].I).IsMap() {
			r[a].X.(liveMap).reset()
		} else {
			clear(entries(r[a].X))
		}
	case OpMapLen:
		r[a].I = mapLength(r[b])
	case OpMemoWriteRef:
		// Capture the operand before the store. A fault discards the whole plan.
		f.recordUpdate(fn, *pc, r)
		if p := plainCell(&r[a], b); p != nil {
			*p = r[c]
		} else {
			f.writeRef(r[a], b, r[c])
		}
	default:
		runSequence(r, in)
	}
	return slowContinue, nil
}

// Only box multiple values at the host boundary.
func (inst *Instance) returnValue(results []Slot, kinds []Kind) (Value, error) {
	switch len(results) {
	case 0:
		return Value{}, nil
	case 1:
		return inst.expose(results[0], kinds[0])
	}
	out := make([]Value, len(results))
	for i, v := range results {
		value, err := inst.expose(v, kinds[i])
		if err != nil {
			return Value{}, err
		}
		out[i] = value
	}
	return Value{Slot{X: out}, Tuple}, nil
}
