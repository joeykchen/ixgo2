package engine

import (
	"runtime"
	"unicode/utf8"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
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

// Only reusable functions leave a cached window on return. Observers
// may still require a fresh window for this particular call.
func (f *Func) pushCall(top *Frame, callee *Function, env *Closure, args []Slot, base int, dst Reg, reuse bool) {
	var cached *Closure
	switch {
	case reuse && callee == top.cachedFn:
		cached = top.cachedEnv
		top.cachedFn, top.cachedEnv = nil, nil
	case reuse && callee == top.cachedFn2:
		cached, base = top.cachedEnv2, top.cached2Base
		top.cachedFn2, top.cachedEnv2, top.cached2Base = nil, nil, 0
	default:
		f.pushFresh(top, callee, env, args, base, dst)
		return
	}
	next := base + callee.Size
	childRegs := f.state.Regs[base:next]
	if len(args) != 0 {
		vm.CopyRegisters(childRegs, args)
	}
	if env != nil && env != cached {
		env.install(childRegs, true)
	}
	for _, z := range callee.resetRegs {
		childRegs[z] = Slot{}
	}
	// Leave the second window untouched when reusing the first.
	if top.cachedFn2 != nil {
		next = top.cached2Base + top.cachedFn2.Size
	}
	f.state.Frames = append(f.state.Frames, Frame{Fn: callee, env: env, Base: base, nextBase: next, dst: dst})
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
	f.flushCached(&f.state.Frames[len(f.state.Frames)-1])
}

func (f *Func) flushCached(top *Frame) {
	if top.cachedFn != nil || top.cachedFn2 != nil {
		f.flushFrameCache(top)
	}
}

func (f *Func) flushAllCaches() {
	for i := range f.state.Frames {
		f.flushCached(&f.state.Frames[i])
	}
}

type slowAction uint8

const (
	slowContinue slowAction = iota
	slowDispatch
	slowReturn
)

// ExecuteBatch keeps registers, code and PC in locals until it must yield.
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
	var method methodLookup
	var active *hostLeaf
	defer func() {
		*remaining = left
		if active != nil { // interrupted adapter, including runtime.Goexit
			f.state.hostScratch.abort()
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
		var rejected int
		r := f.state.Regs[top.Base : top.Base+fn.Size]
		base := top.childBase()
		room := len(f.state.Regs) - base
		for left > 0 {
			in := &code[pc]
			pc++
			left--
		runOp:
			var chain *hostChain
			a, b, c := in.D, in.A, in.B
			switch in.Op {
			case vm.Move, vm.CopyInt, vm.CopyFloat, vm.CopyBool:
				// Only a planned pair needs to read and write the saved PC and budget.
				if c != 0 {
					b, pc, left = in.CopySource(r, pc, left)
				}
				in.CopyTo(&r[a], &r[b])
			case vm.IAddImm:
				r[a].PutInt(r[b].I + vm.Immediate(c))
			case vm.IAdd:
				r[a].PutInt(r[b].I + r[c].I)
			case vm.ISub:
				r[a].PutInt(r[b].I - r[c].I)
			case vm.IMul:
				r[a].PutInt(r[b].I * r[c].I)
			case vm.FAdd:
				r[a].PutFloat(r[b].F + r[c].F)
			case vm.FSub:
				r[a].PutFloat(r[b].F - r[c].F)
			case vm.FMul:
				r[a].PutFloat(r[b].F * r[c].F)
			case vm.FDiv:
				r[a].PutFloat(r[b].F / r[c].F)
			case vm.I2F:
				r[a].PutFloat(float64(r[b].I))
			case vm.F2I:
				r[a].PutInt(int(r[b].F))
			case vm.INeg:
				r[a].PutInt(-r[b].I)
			case vm.FNeg:
				r[a].PutFloat(-r[b].F)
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
				r[a].PutBool(r[b].I == r[c].I)
			case vm.INe:
				r[a].PutBool(r[b].I != r[c].I)
			case vm.ILt:
				r[a].PutBool(r[b].I < r[c].I)
			case vm.ILe:
				r[a].PutBool(r[b].I <= r[c].I)
			case vm.IGt:
				r[a].PutBool(r[b].I > r[c].I)
			case vm.IGe:
				r[a].PutBool(r[b].I >= r[c].I)
			case vm.Not:
				r[a].PutBool(!r[b].B)
			case vm.NextImm, vm.Next:
				r[b].I++
				limit := vm.Immediate(c)
				if in.Op == vm.Next {
					limit = r[c].I
				}
				if r[b].I < limit {
					end := pc - 1
					pc = int(a)
					if vm.FloatCandidate(code, pc, end, left, rejected) {
						pc, left = vm.FloatLoop(code, r, pc, end, left, r[b].I, limit, &rejected)
					}
				}
			case opInvariantNext:
				next := &fn.Code[pc-1]
				cost := int(a - next.D)
				// Reenter through the full header after a suspension or on a
				// short budget. Observers and other tasks see every operation.
				if top.PC > int(next.D) || left < cost || parked != nil || !f.canElideCalls() {
					in = next
					goto runOp
				}
				r[b].I++
				limit := vm.Immediate(c)
				if next.Op == vm.Next {
					limit = r[c].I
				}
				if r[b].I < limit {
					left -= cost
					pc = int(a)
				}
			case vm.Zero:
				r[a] = Slot{}
			case OpBuiltin:
				f.flushCached(top)
				fn.Operations[b].run(r)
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
				r[a].PutInt(globals[b].I)
			case vm.LoadFloat:
				r[a].PutFloat(globals[b].F)
			case vm.LoadBool:
				r[a].PutBool(globals[b].B)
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
			case opLenRune:
				r[a].I = len(sliceOf[rune](r[b].X))
			case opGetRune:
				r[a].I = int(sliceOf[rune](r[b].X)[r[c].I])
			case opSetRune:
				sliceOf[rune](r[a].X)[r[b].I] = rune(r[c].I)
			case opLenString:
				r[a].I = len(sliceOf[string](r[b].X))
			case opGetString:
				r[a].Text = sliceOf[string](r[b].X)[r[c].I]
			case opSetString:
				sliceOf[string](r[a].X)[r[b].I] = r[c].Text
			case OpArrayRead:
				if !storage.FastElements(&r[a], storage.ScriptCell(&r[b], c), false) {
					r[a] = Slot{X: arrayElements(f.location(r[b], c), OpArrayRead)}
				}
			case OpArrayView:
				// A direct script cell has no heap owner. Other addresses
				// must retain the owner before exposing its backing slice.
				cell := storage.ScriptCell(&r[b], c)
				if cell == nil {
					f.state.Instance.finalizers.borrow(r[b], c)
					cell = f.location(r[b], c)
				}
				r[a] = Slot{X: arrayElements(cell, OpArrayView)}
			case OpArrayEdit:
				if !storage.FastElements(&r[a], storage.ScriptCell(&r[b], c), true) {
					r[a] = Slot{X: arrayElements(f.location(r[b], c), OpArrayEdit)}
				}
			case OpBox:
				v := r[b]
				r[a] = Slot{X: &v}
			case opLocal:
				original := &fn.Code[pc-1]
				if top.PC != 0 || fn != f.state.Entry || len(f.state.Frames) != 1 || parked != nil || !f.canElideCalls() {
					in = original
					goto runOp
				}
				f.initLocal(fn, r, *original, b)
			case opCompareCells:
				if left < 2 || parked != nil || !f.canElideCalls() {
					in = &fn.Code[pc-1]
					goto runOp
				}
				// No writes or yields between the reads and the comparison.
				next := code[pc]
				r[a] = *r[b].X.(*Slot)
				pc++
				left--
				r[next.D] = *r[next.A].X.(*Slot)
				pc++
				left--
				fn.Operations[code[pc-1].A].run(r)
				r[a], r[next.D] = Slot{}, Slot{}
			case opReadElementField:
				if left == 0 || parked != nil || !f.canElideCalls() {
					in = &fn.Code[pc-1]
					goto runOp
				}
				elem := &sliceOf[Slot](r[b].X)[r[c].I]
				if elem.Kind == storage.ViewKind {
					in = &fn.Code[pc-1]
					goto runOp
				}
				get := code[pc]
				pc++
				left--
				// A previous short batch may have left a full row snapshot.
				// Clear it before publishing a possibly aliased destination.
				r[a] = Slot{}
				r[get.D] = storage.Copy(elem.X.(Fields)[get.B])
			case OpReadCell:
				src := r[b].X.(*Slot)
				if src.Kind == storage.ViewKind {
					storage.Load(&r[a], src)
				} else {
					moveSlot(&r[a], src)
				}
			case OpWriteCell:
				storage.Store(r[a].X.(*Slot), r[b])
			case OpMethodCall:
				if cost := method.run(f, *in, code[pc], r, base, left); cost != 0 {
					left -= cost
					pc++
					continue
				}
				in = &fn.Code[pc-1]
				goto runOp
			case OpClosureCall:
				callee := fn.Module.code.Funcs[b]
				if int(c) > left || parked != nil || !f.canElideCalls() || callee.Size > room || len(f.state.Frames) >= MaxCallFrames {
					in = &fn.Code[pc-1]
					goto runOp
				}
				left -= int(c)
				pc += int(c)
				call := fn.Code[pc-1]
				args := r[int(call.B) : int(call.B)+len(callee.Params)]
				top.PC = pc
				f.pushCall(top, callee, nil, args, base, call.D, true)
				// Capture cells may change on every loop iteration, even
				// when the child reuses its previous register window.
				_, child := f.currentFrame()
				for _, capture := range callee.Captures {
					child[capture.Dst] = Slot{X: r[capture.Src].X.(*Slot)}
				}
				continue dispatch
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
					r[a] = t.boxNativeScalar(f, r[b])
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
				in = &fn.Code[pc-1]
				goto runOp
			case OpHostChain:
				link := &fn.chains[a]
				if !link.fits(left, room, len(f.state.Frames)) || !f.canElideCalls() && !link.unobserved(f) ||
					link.setter != nil && !link.setter.canRunFast(&r[link.setterRecv]) {
					in = &fn.Code[pc-1]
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
			case OpMemoCall:
				callee := fn.Module.code.Funcs[b]
				args := r[int(c) : int(c)+len(callee.Params)]
				if MemoCall(f, callee, args, r[a:]) {
					continue
				}
				f.flushCached(top)
				f.enter(callee, nil, args, a, pc)
				continue dispatch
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
							if p.Deref {
								if v := borrowCell(storage.ScriptCell(&r[c], p.Result)); v != nil {
									r[a] = *v
									left -= 2
									continue
								}
							} else if p.Guard != nil {
								r[a] = p.guardedField(f.state.Instance, r[c], &left)
								continue
							} else {
								f.flushCached(top)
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
					f.pushCall(top, callee, nil, args, base, a, parked == nil)
				} else {
					f.flushCached(top)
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
						f.pushCall(top, callee, env, args, base, a, true)
						continue dispatch
					}
					f.flushCached(top)
					f.enter(callee, env, args, a, pc)
					continue dispatch
				}
				f.flushCached(top)
				f.enter(nil, nil, nil, a, pc)
				continue dispatch
			case OpReturn, OpMemoReturn:
				if top.cachedFn != nil || top.cachedFn2 != nil {
					f.flushFrameCache(top)
				}
				childBase := top.Base
				childEnv := top.env
				top.history = nil
				top.env = nil
				results := r[int(a) : int(a)+len(fn.Results)]
				if in.Op == OpMemoReturn {
					f.memoReturn(fn, results)
				}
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
					vm.CopyRegisters(f.state.Regs[dst:], results)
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
					r[a] = fieldAddress(r[b], int(c)-1)
					continue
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
					} else if src := &rec[next.B-1]; src.Kind == storage.ViewKind {
						storage.Load(&r[next.D], src)
					} else {
						moveSlot(&r[next.D], src)
					}
				}
			case OpReadRef:
				if p := borrowCell(storage.ScriptCell(&r[b], c)); p != nil {
					moveSlot(&r[a], p)
				} else {
					r[a] = f.readRef(r[b], c)
				}
			case OpWriteRef:
				if p := storage.PlainCell(&r[a], b); p != nil {
					moveSlot(p, &r[c])
				} else {
					f.writeRef(r[a], b, r[c])
				}
			case OpNewRecord:
				r[a].X = r[b].X.(*RecordShape).Zero.Clone()
			case OpCopyRecord:
				if next := code[pc]; next.Op == OpCall && next.B == a && a != b {
					callee := fn.Module.code.Funcs[next.A]
					if p := callee.Leaf; p != nil && p.Borrow && callee.Size <= room && f.allowLeaf(callee, left-1) {
						f.flushCached(top)
						r[next.D] = p.run(callee, f.state.Regs[base:base+callee.Size], r[int(b):int(b)+1])
						left -= 1 + int(callee.BodyEnd)
						pc++
						continue
					}
				}
				r[a].X = r[b].X.(Fields).Clone()
			case OpInitField:
				v := r[c]
				if child, ok := v.X.(Fields); ok {
					v.X = child.Clone()
				}
				r[a].X.(Fields)[b] = v
			case OpGetField:
				storage.Load(&r[a], &r[b].X.(Fields)[c])
			case OpMapLen:
				r[a].I = mapLength(r[b])
			case OpMapIter:
				if c != 0 && parked == nil && f.canElideCalls() && f.runMapRange(top, r, &pc, &left) {
					continue
				}
				r[a] = mapIterator(r[b])
			case OpMapNext:
				mapNext(r[b], r[a:a+1+c])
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
				if seq := sequenceFor(in.Op); seq != nil {
					seq.step(r, Instruction{Op: in.Op - seq.Length, D: a, A: b, B: c})
					continue
				}
				f.flushCached(top)
				action, slowErr := f.execSlow(top, fn, r, globals, *in, &pc, &left, &inAdapter, parked)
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
					x = borrowCell(storage.ScriptCell(x, pair.field))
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
		vm.CopyRegisters(f.state.Regs[targetBase:], args)
	}
	f.state.Push(callee, targetBase, dst)
	if env != nil {
		f.state.Frames[len(f.state.Frames)-1].env = env
		env.install(f.state.Regs[targetBase:targetBase+callee.Size], true)
	}
}

//go:noinline
func (f *Func) execSlow(top *Frame, fn *Function, r, globals []Slot, in Instruction, pc, left *int, inAdapter *bool, parked *bool) (slowAction, error) {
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
		f.releaseDeadAtGC(*pc)
		runtime.GC()
		if q := f.state.Instance.finalizers; q != nil {
			runtime.Gosched()
			if q.schedule(f) {
				top.PC = *pc
				return slowReturn, nil
			}
		} else if f.state.Instance.interrupt.Stopped() {
			top.PC, *left = *pc, 0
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
		next := f.runCallback(r, r[a].X.(*CallbackHost), b, *pc)
		*inAdapter = false
		if f.state.Instance.interrupt.Stopped() {
			return slowReturn, ErrBudget
		}
		if next == 0 {
			return slowDispatch, nil
		}
		*pc = next
	case OpNativeQuery:
		r[a].X.(NativeQuery).invoke(f.state.Instance, r)
		if f.state.Instance.interrupt.Stopped() {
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
		f.registerDefer(stack, owner, callee, env, args, a)
	case OpAcquire:
		r[a] = f.acquire(top, r[b], r[c].B)
	case OpDrain, OpUnwind:
		if d := top.pending; d != nil {
			top.pending = d.previous
			f.state.deferredSlots -= len(d.args) + 1
			if d.guard != nil {
				d.guard.release()
				f.freeDefer(d)
				*pc--
				break
			}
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
	case OpChanMake, OpChanSend, OpChanRecv, OpChanRecvOK, OpChanClose, OpChanLen, OpChanCap:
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
