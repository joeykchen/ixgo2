package engine

import (
	"runtime"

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
				f.state.Instance.finalizers.borrow(r[b], c)
				r[a] = Slot{X: arrayElements(f.location(r[b], c), OpArrayView)}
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
