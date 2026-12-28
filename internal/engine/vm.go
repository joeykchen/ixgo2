package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ExecuteBatch keeps registers, code and PC in locals until it must yield.
// Restore the interpreter loop after a fault without recursing in Go or
// refreshing the caller's budget. All active frames must run their defers.
// A non-nil parked requests a stop at the next frame boundary. A coroutine
// switch parks the frame instead of leaving it.
func ExecuteBatch(f *Func, remaining *int, result *Value, parked *bool) error {
	return f.executeBatch(remaining, result, parked, &vm.Poll{Abort: &f.state.Instance.interrupt})
}

func (f *Func) executeBatch(remaining *int, result *Value, parked *bool, poll *vm.Poll) (err error) {
	if f.state.Words != nil {
		return f.executeWords(remaining, result, parked, poll)
	}
	pc, left := 0, *remaining
	var inAdapter bool
	var method methodLookup
	var active *hostLeaf
	var contextual *Function
	defer func() {
		*remaining = left
		if active != nil { // interrupted adapter, including runtime.Goexit
			f.state.hostScratch.abort()
		}
		f.flushAllCaches()
		if v := recover(); v != nil {
			if active != nil {
				*remaining += active.restore(f, pc)
			} else if contextual != nil {
				// Restore the synthetic frame only for a host fault.
				f.enter(contextual, nil, nil, 0, pc)
				pc = 1
			}
			f.raiseFault(pc-1, v, inAdapter)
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
			// Keep common operations interleaved with engine calls local.
			// RunValueFrame handles longer runs of scalar instructions.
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
				r[a].PutFloat(r[b].Float() + r[c].Float())
			case vm.Jump:
				pc = int(a)
			case vm.True, vm.False:
				if r[b].Bool() == (in.Op == vm.True) {
					pc = int(a)
				}
			case vm.NextImm, vm.Next:
				pc, left = in.NextValues(code, r, pc, left, &rejected)
			case opInvariantNext:
				next := &fn.Code[pc-1]
				cost := int(a - next.D)
				// Reenter through the full header after a suspension or on a
				// short budget. Observers and other tasks see every operation.
				if top.PC > int(next.D) || left < cost || !f.canFuse(parked) {
					goto fallback
				}
				if i, limit := next.Advance(r); i < limit {
					left -= cost
					pc = int(a)
				}
			case opMapEnd:
				f.state.finishMapIter(r[a].X)
				fallthrough
			case vm.Zero:
				r[a] = Slot{}
			case OpBuiltin:
				f.flushCached(top)
				fn.Operations[b].run(r)
			case opInstanceHost:
				if fn.CallPlans[b].output && !f.state.Instance.printToStdout {
					goto fallback
				}
				fallthrough
			case OpDirectHost, vm.Host:
				var entered bool
				if f.inCallback() {
					f.flushCached(top)
					inAdapter = true
					entered = f.nestedHost(top, r, *in, pc)
					inAdapter = false
				} else if in.Op == OpDirectHost {
					hc := &fn.hostCalls[b]
					hc.invoke(CallFrame{regs: r, site: hc.site, layout: hc.layout, instance: f.state.Instance})
				} else if in.Op == opInstanceHost {
					fn.CallPlans[b].callInstance(f.state.Instance, r, a)
				} else {
					fn.invokeHost(f.state.Instance, r, a, b)
				}
				if !entered && fn.Calls[b].CheckResults {
					fn.restoreHostResults(f.state.Instance, r[a:], b)
				}
				if poll.Stopped() {
					top.PC = pc
					return ErrBudget
				}
				if entered {
					continue dispatch
				}
			case opLenI:
				r[a].PutInt(len(sliceOf[int](r[b].X)))
			case opGetI:
				r[a].PutInt(sliceOf[int](r[b].X)[r[c].I])
			case opSetI:
				sliceOf[int](r[a].X)[r[b].I] = r[c].I
			case opLenF:
				r[a].PutInt(len(sliceOf[float64](r[b].X)))
			case opGetF:
				r[a].PutFloat(sliceOf[float64](r[b].X)[r[c].I])
			case opSetF:
				sliceOf[float64](r[a].X)[r[b].I] = r[c].Float()
			case opLenAny:
				r[a].PutInt(len(sliceOf[any](r[b].X)))
			case opGetAny:
				r[a] = Slot{X: sliceOf[any](r[b].X)[r[c].I]}
			case opSetAny:
				sliceOf[any](r[a].X)[r[b].I] = r[c].X
			case opLenBool:
				r[a].PutInt(len(sliceOf[bool](r[b].X)))
			case opGetBool:
				r[a].PutBool(sliceOf[bool](r[b].X)[r[c].I])
			case opSetBool:
				sliceOf[bool](r[a].X)[r[b].I] = r[c].Bool()
			case opLenByte:
				r[a].PutInt(len(sliceOf[byte](r[b].X)))
			case opGetByte:
				r[a].PutInt(int(sliceOf[byte](r[b].X)[r[c].I]))
			case opSetByte:
				sliceOf[byte](r[a].X)[r[b].I] = byte(r[c].I)
			case opLenRune:
				r[a].PutInt(len(sliceOf[rune](r[b].X)))
			case opGetRune:
				r[a].PutInt(int(sliceOf[rune](r[b].X)[r[c].I]))
			case opSetRune:
				sliceOf[rune](r[a].X)[r[b].I] = rune(r[c].I)
			case opLenString:
				r[a].PutInt(len(sliceOf[string](r[b].X)))
			case opGetString:
				r[a].PutText(sliceOf[string](r[b].X)[r[c].I])
			case opSetString:
				sliceOf[string](r[a].X)[r[b].I] = r[c].Text()
			case OpArrayRead, OpArrayEdit:
				if !storage.FastElements(&r[a], storage.ScriptCell(&r[b], c), in.Op == OpArrayEdit) {
					r[a] = Slot{X: arrayElements(f.location(r[b], c), in.Op)}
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
			case OpBox:
				v := r[b]
				r[a] = Slot{X: &v}
			case opFrameCell:
				if !f.canFuse(parked) || top.Base+int(a) >= maxFrameCells {
					goto fallback
				}
				r[a] = Slot{X: f.state.frameCell(top.Base+int(a), r[b], vm.Kind(c))}
			case opLocal:
				if top.PC != 0 || fn != f.state.Entry || len(f.state.Frames) != 1 || !f.canFuse(parked) {
					goto fallback
				}
				f.initLocal(fn, r, fn.Code[pc-1], b)
			case opCompareCells:
				if left < 2 || !f.canFuse(parked) {
					goto fallback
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
				if left == 0 || !f.canFuse(parked) {
					goto fallback
				}
				elem := &sliceOf[Slot](r[b].X)[r[c].I]
				if elem.Kind() == storage.ViewKind {
					goto fallback
				}
				get := code[pc]
				pc++
				left--
				// A previous short batch may have left a full row snapshot.
				// Clear it before publishing a possibly aliased destination.
				r[a] = Slot{}
				r[get.D] = storage.Copy(elem.X.(Fields)[get.B])
			case OpReadCell:
				storage.Load(&r[a], captureCell(r[b].X))
			case OpWriteCell:
				storage.Store(captureCell(r[a].X), r[b])
			case OpMethodCall:
				if cost := method.run(f, *in, code[pc], r, base, left); cost != 0 {
					left -= cost
					pc++
					continue
				}
				goto fallback
			case OpClosureCall:
				callee := fn.Module.code.Funcs[b]
				if int(c) > left || !f.canFuse(parked) {
					goto fallback
				}
				call := fn.Code[pc+int(c)-1]
				if call.Op != OpDeferIndirect && (callee.Size > room || f.state.framesLeft() <= 0) {
					goto fallback
				}
				left -= int(c)
				pc += int(c)
				args := r[int(call.B) : int(call.B)+len(callee.Params)]
				if call.Op == OpDeferIndirect {
					d := f.registerDefer(&f.state.callStack, top, callee, nil, args, call.D)
					d.capture(r)
					continue
				}
				top.PC = pc
				f.pushCall(top, callee, nil, args, base, call.D, true)
				// Capture cells may change on every loop iteration, even
				// when the child reuses its previous register window.
				_, child := f.currentFrame()
				for _, capture := range callee.Captures {
					child[capture.Dst] = Slot{X: r[capture.Src].X}
				}
				continue dispatch
			case OpClosure:
				r[a] = Slot{X: fn.Module.code.Funcs[b].capture(r, r[a].X)}
			case opBorrowScalar:
				cell, ok := r[b].X.(*Slot)
				if !ok || cell == nil || r[b].I != 0 {
					goto fallback
				}
				addr := scalarAddress(cell, r[c].X.(*DynamicType).NilPointer)
				if addr == nil {
					goto fallback
				}
				r[a] = Slot{X: addr}
			case OpInterfaceBox:
				t := r[c].X.(*DynamicType)
				if t.Native && r[b].X == nil {
					r[a] = t.boxNativeScalar(f, r[b])
				} else if t.Kind == PointerKind && t.reusePointer(f.state.Instance, &r[a], &r[b]) {
					continue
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
				goto fallback
			case OpHostMethod:
				callee := fn.Module.code.Funcs[b]
				h := callee.HostLeaf
				if !h.fits(f, left, room) || f.inCallback() || !f.canSkipCall(callee) {
					goto fallback
				}
				recv := attachedHandle(&r[c], h.path)
				if recv == nil {
					goto fallback
				}
				top.PC, active = pc, h
				left -= h.cost
				pc = h.hostPC
				if invoke := callee.Calls[0].Method; invoke != nil {
					invoke(r, a, recv, c+1)
				} else {
					h.invokeMethod(f, recv, r[c:], r[a:])
				}
				goto hostDone
			case OpHostChain:
				link := &fn.chains[a]
				if f.inCallback() || !link.fits(f, left, room) || !f.canElideCalls() && !f.unobserved(fn, link) ||
					link.setter != nil && !link.setter.canRunFast(&r[link.setterRecv]) {
					goto fallback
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
			case OpCall, OpIndirect:
				var callee *Function
				var env *Closure
				if in.Op == OpCall {
					callee = fn.Module.code.Funcs[b]
					switch callee.FastKind {
					case FastNone:
					case fastContext:
						if f.canRunContext(callee, base, room, left, parked) {
							top.PC = pc
							contextual, inAdapter = callee, true
							left-- // OpHostCallback
							f.invokeContextLeaf(top, callee, base, r, a, c)
							contextual, inAdapter = nil, false
							if poll.Stopped() {
								return ErrBudget
							}
							left-- // OpReturn (no continuation jump)
							continue
						}
					case fastForward:
						if parked == nil && f.inlineBlock(top, nil, r, *in, &left) {
							continue
						}
					default:
						if p, ok := f.inlineCall(top, callee, r, *in, base, room, &left); ok {
							if p == nil {
								continue
							}
							active = p
							goto invokeHost
						}
					}
				} else {
					env, _ = r[b].X.(*Closure)
					if env == nil {
						panic(nilPointerError{})
					}
					callee = env.Fn
					if (callee.FastKind == fastBlock || callee.FastKind == FastLeaf) && parked == nil &&
						f.inlineBlock(top, env, r, *in, &left) {
						continue
					}
					if p := env.voidAdapter(f, left, room); p != nil {
						left -= p.cost
						active = p
						goto invokeHost
					}
				}
				args := r[int(c) : int(c)+len(callee.Params)]
				if f.state.framesLeft() > 0 && callee.Size <= room && (env == nil || parked == nil) {
					top.PC = pc
					f.pushCall(top, callee, env, args, base, a, parked == nil)
				} else {
					f.flushCached(top)
					f.enter(callee, env, args, a, pc)
				}
				continue dispatch
			case OpReturn, OpMemoReturn:
				if done, err := f.returnFrame(top, r, *in, result, parked == nil); done {
					return err
				}
				continue dispatch
			case OpFieldAddr:
				f.projectFields(r, *in, code, &pc, &left)
			case OpReadRef:
				f.loadRef(&r[a], &r[b], c)
			case OpWriteRef:
				if p := storage.PlainCell(&r[a], b); p != nil {
					*p = r[c]
				} else {
					f.writeRef(r[a], b, r[c])
				}
			case OpNewRecord:
				r[a] = Slot{X: r[b].X.(*RecordShape).Zero.Clone()}
			case OpCopyRecord:
				if next := code[pc]; next.Op == OpCall && next.B == a && a != b {
					callee := fn.Module.code.Funcs[next.A]
					if p := callee.Leaf; p != nil && p.Borrow && callee.Size <= room && f.allowLeaf(callee, left-1) {
						f.flushCached(top)
						p.run(&r[next.D], callee, f.state.Regs[base:base+callee.Size], r[int(b):int(b)+1])
						left -= 1 + int(callee.BodyEnd)
						pc++
						continue
					}
				}
				r[a] = Slot{X: r[b].X.(Fields).Clone()}
			case OpInitField:
				v := r[c]
				if child, ok := v.X.(Fields); ok {
					v.X = child.Clone()
				}
				r[a].X.(Fields)[b] = v
			case OpGetField:
				storage.Load(&r[a], &r[b].X.(Fields)[c])
			case OpMapLen:
				r[a].PutInt(mapLength(r[b]))
			case OpMapIter, opMapCursor:
				if c != 0 && f.canFuse(parked) && f.runMapRange(top, r, &pc, &left) {
					continue
				}
				var cache *funcState
				if in.Op == opMapCursor {
					cache = &f.state
				}
				startMapIter(&r[a], r[b].I, r[b].X, cache)
			case opMapChunk:
				// A keyless range only advances the cursor, regardless of map storage.
				// Next has already consumed one instruction.
				end := int(code[pc].D)
				if left >= end-pc && f.canFuse(parked) {
					if body := int(code[end].A); body != 0 && (c == 0 || Kind(r[b].I).IsMap()) {
						pc, left = runMapChunk(r, code[:end], pc-1, body, left+1)
						continue
					}
					if c > 0 && Kind(r[b].I).IsScalar() {
						left++
						runScriptMapRange(r[b], r, code[:end+1], pc-1, &pc, &left)
						continue
					}
				}
				fallthrough
			case OpMapNext:
				mapNext(r[b], r[a:a+1+c])
			case OpPointerEqual:
				r[a].PutBool(pointerKey(r[b]) == pointerKey(r[c]))
			case OpLocalAddr:
				r[a] = Slot{I: -1 - top.Base - int(b)}
			case OpGlobalAddr:
				r[a] = Slot{X: &globals[b]}
			default:
				if in.Op < vm.Extension {
					pc--
					left++
					calls := fn.Calls
					if f.inCallback() {
						calls = nil
					}
					pc = vm.RunValueFrame(code, r, pc, &left, &pc, globals, calls, poll, &rejected)
					continue
				}
				if seq := sequenceFor(in.Op); seq != nil {
					seq.step(r, Instruction{Op: in.Op - seq.Length, D: a, A: b, B: c})
					continue
				}
				f.flushCached(top)
				action, slowErr := f.execSlow(top, fn, r, globals, *in, &pc, &left, &inAdapter, parked, poll)
				if action == slowReturn {
					return slowErr
				}
				if action == slowDispatch {
					continue dispatch
				}
			}
			continue

		fallback:
			// Retry the original instruction without charging it a second time.
			in = &fn.Code[pc-1]
			goto runOp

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
					x = borrowReceiver(storage.ScriptCell(x, pair.field), active.Bound)
				}
				if x != nil {
					pc = active.hostPC
					pair.call(&r[a], x, &r[c+pair.y])
				} else {
					active.invoke(f, base, r[c:], r, a, &pc, &left, poll)
				}
			case adapterVoid:
				pc = active.hostPC
				inAdapter = true
				active.Bound.voidFn()
				inAdapter = false
			default:
				active.invoke(f, base, r[c:], r, a, &pc, &left, poll)
			}
			if active.returnsAny && active.store.pc == 0 {
				f.state.Instance.restoreOwner(&r[a])
			}
		hostDone:
			adapter, adapterPC := active, pc
			active = nil
			pc = top.PC
			if poll.Stopped() {
				left += adapter.refund(adapterPC)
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
