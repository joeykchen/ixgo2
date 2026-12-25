package engine

import "github.com/joeykchen/ixgo2/internal/engine/storage"

// borrowCell is for immediate reads only. A watched interface always has
// a current value, whereas other views may compute their value on demand.
func borrowCell(p *Slot) *Slot {
	if p == nil || p.Kind != storage.ViewKind {
		return p
	}
	if a, ok := p.X.(*anyField); ok {
		return &a.value
	}
	return nil
}

type hostScratch struct {
	operands [3]Slot
	result   Slot
	window   [12]Slot
}

// Only adapters which need a temporary slot or a child window pay for it.
func (f *Func) scratch() *hostScratch {
	if f.state.hostScratch == nil {
		f.state.hostScratch = new(hostScratch)
	}
	return f.state.hostScratch
}

func borrowField(f *Func, field *Slot, scratchIdx int) (*Slot, bool) {
	if p := borrowCell(field); p != nil {
		return p, false
	}
	dst := &f.scratch().operands[scratchIdx]
	storage.Load(dst, field)
	return dst, true
}

// Both borrowed operands and copied arguments were charged for a hit.
// A failed type assertion forwards the original argument at the lower cost.
func (op hostOperand) project(i *Instance, src *Slot, left *int) *Slot {
	if op.unboxField != 0 {
		return &src.X.(Fields)[op.unboxField-1]
	}
	if v, ok := i.matchRecord(src.X, op.guard); ok {
		return &v.value.X.(Fields)[op.guardField]
	}
	*left += projectionHit - projectionMiss
	return nil
}

func (op hostOperand) borrow(f *Func, args []Slot, scratchIdx int, pc, left *int) (*Slot, bool) {
	src := &args[op.src]
	if op.pc != 0 {
		*pc = int(op.pc)
		return borrowCell(storage.ScriptCell(src, op.field)), false
	}
	if op.guard != nil || op.unboxField != 0 {
		if field := op.project(f.state.Instance, src, left); field != nil {
			return borrowField(f, field, scratchIdx)
		}
	}
	return src, false
}

// Only a projected copy belongs to the adapter. A borrowed operand
// may still be live in its caller after the host returns.
func releaseOperand(value *Slot, copied bool) {
	if copied {
		*value = Slot{}
	}
}

func copyScalar(dst, src *Slot) {
	dst.I, dst.F, dst.B, dst.Kind = src.I, src.F, src.B, src.Kind
}

func assignSlot(dst, src *Slot) {
	if src.X == nil && src.Text == "" {
		copyScalar(dst, src)
	} else {
		*dst = *src
	}
}

// Move a host result while releasing its source storage. Scalar slots avoid
// carrying stale interface and text fields through the transfer.
func transferSlot(dst, src *Slot) {
	if src.X == nil && src.Text == "" && dst.X == nil && dst.Text == "" {
		copyScalar(dst, src)
		clearScalar(src)
		return
	}
	*dst = *src
	*src = Slot{}
}

func clearSlot(d *Slot) {
	if d.X != nil || d.Text != "" {
		*d = Slot{}
	} else {
		clearScalar(d)
	}
}

func clearScalar(slot *Slot) { slot.I, slot.F, slot.B, slot.Kind = 0, 0, false, 0 }

// The fused OpWriteRef is a separate script instruction. A host may
// abort the instance before it runs.
func (p *hostLeaf) writeBack(f *Func, args []Slot, pc *int, val *Slot) {
	if f.state.Instance.interrupt.Stopped() {
		return
	}
	*pc = int(p.store.pc)
	addr := &args[p.store.src]
	if dst := storage.ScriptCell(addr, p.store.field); dst != nil {
		storage.StoreSlot(dst, val)
		return
	}
	f.writeRef(*addr, p.store.field, *val)
}

// The dispatch loop handles pairs and void calls directly. Use an ordinary
// argument window when a storage callback could invalidate a borrowed operand.
func (p *hostLeaf) invoke(f *Func, base int, args, caller []Slot, dst Reg, pc, left *int) {
	a := p.args
	switch p.mode {
	case tripleDirect:
		*pc = p.hostPC
		p.Bound.Triple(&caller[dst], &args[a[0].src], &args[a[1].src], &args[a[2].src])
		return
	case tripleRead0:
		*pc = int(a[0].pc)
		if x := borrowCell(storage.ScriptCell(&args[a[0].src], a[0].field)); x != nil {
			*pc = p.hostPC
			p.Bound.Triple(&caller[dst], x, &args[a[1].src], &args[a[2].src])
			return
		}
	case tripleRead01:
		*pc = int(a[0].pc)
		if x := borrowCell(storage.ScriptCell(&args[a[0].src], a[0].field)); x != nil {
			*pc = int(a[1].pc)
			if y := borrowCell(storage.ScriptCell(&args[a[1].src], a[1].field)); y != nil {
				*pc = p.hostPC
				p.Bound.Triple(&caller[dst], x, y, &args[a[2].src])
				return
			}
		}
	}
	if b := p.Bound; b != nil {
		if b.Pair != nil && a[1].pc == 0 {
			if x, s0 := a[0].borrow(f, args, 0, pc, left); x != nil {
				y, s1 := a[1].borrow(f, args, 1, pc, left)
				var out *Slot
				if p.store.pc == 0 {
					out = &caller[dst]
				} else {
					out = &f.scratch().result
				}
				*pc = p.hostPC
				b.Pair(out, x, y)
				releaseOperand(x, s0)
				releaseOperand(y, s1)
				if p.store.pc != 0 {
					val := *out
					clearSlot(out)
					p.writeBack(f, args, pc, &val)
				}
				return
			}
		} else if b.Triple != nil && p.store.pc == 0 && a[2].pc == 0 {
			if x, s0 := a[0].borrow(f, args, 0, pc, left); x != nil {
				if y, s1 := a[1].borrow(f, args, 1, pc, left); y != nil {
					z, s2 := a[2].borrow(f, args, 2, pc, left)
					*pc = p.hostPC
					b.Triple(&caller[dst], x, y, z)
					releaseOperand(x, s0)
					releaseOperand(y, s1)
					releaseOperand(z, s2)
					return
				}
				releaseOperand(x, s0)
			}
		}
	}
	var child []Slot
	useScratch := false
	if b := p.Bound; b != nil && b.invoke != nil && p.target.Size <= len(f.state.hostScratch.window) && !f.state.inHostScratch {
		child = f.scratch().window[:p.target.Size]
		f.state.inHostScratch = true
		useScratch = true
	} else {
		f.flushTopCache()
		child = f.state.Regs[base+p.size-p.target.Size : base+p.size]
	}
	for _, arg := range a {
		d, src := &child[arg.dst], &args[arg.src]
		if arg.pc != 0 {
			*pc = int(arg.pc)
			if x := borrowCell(storage.ScriptCell(src, arg.field)); x != nil {
				assignSlot(d, x)
			} else {
				f.loadRef(d, src, arg.field)
			}
		} else if arg.guard == nil && arg.unboxField == 0 {
			assignSlot(d, src)
		} else if field := arg.project(f.state.Instance, src, left); field != nil {
			storage.Load(d, field)
		} else {
			*d = *src
		}
	}
	*pc = p.hostPC
	if b := p.Bound; b != nil && b.invoke != nil {
		b.invoke(CallFrame{regs: child, site: b.Site, layout: b.layout})
	} else {
		h := &p.target.Calls[0]
		h.Invoke(child, p.result, h.X, h.Y)
	}
	var store Slot
	if p.store.pc != 0 {
		store = child[p.result]
		clearSlot(&child[p.result])
	} else if len(p.target.Results) != 0 {
		res := &child[p.result]
		transferSlot(&caller[dst], res)
	}
	for _, arg := range a {
		clearSlot(&child[arg.dst])
	}
	if useScratch {
		f.state.inHostScratch = false
	}
	if p.store.pc != 0 {
		p.writeBack(f, args, pc, &store)
	}
}

// Only a fault needs the skipped frames. They contain no deferred work.
// Refund the budget for instructions after the failing read or host call.
func (p *hostLeaf) restore(f *Func, pc int) int {
	parent := f.state.Frames[len(f.state.Frames)-1]
	base := parent.childBase()
	if p.forward != 0 {
		wrapper := parent.Fn.Module.code.Funcs[parent.Fn.Code[parent.PC-1].A]
		f.state.Frames = append(f.state.Frames, Frame{Fn: wrapper, Base: base, PC: p.forward})
		base += wrapper.Size
	}
	f.state.Frames = append(f.state.Frames, Frame{Fn: p.target, Base: base})
	refund := p.cost - p.forward - pc
	if pc >= p.hostPC {
		refund -= p.projectCost + p.guardCount*projectionHit
	}
	return refund
}

func (s *fieldSetter) canRunFast(recv *Slot) bool {
	if s.costNil != 0 && recv.X == nil && recv.I == 0 {
		return true
	}
	return storage.ScriptCell(recv, s.writeField) != nil
}

func (s *fieldSetter) run(f *Func, recv *Slot, val Slot, left *int, projected bool) bool {
	if s.costNil != 0 && recv.X == nil && recv.I == 0 {
		*left -= s.costNil
		return true
	}
	dst := storage.ScriptCell(recv, s.writeField)
	if dst == nil {
		return false
	}
	cost := s.cost
	if !projected {
		if v, ok := f.state.Instance.matchRecord(val.X, s.guard); ok {
			val = storage.Read(v.value.X.(Fields)[s.guardField])
		} else {
			cost -= projectionHit - projectionMiss
		}
	}
	*left -= cost
	storage.StoreSlot(dst, &val)
	return true
}

func (c *hostChain) unobserved(f *Func) bool {
	var firstTarget, firstGuard *Function
	if c.first != nil {
		firstTarget, firstGuard = c.first.target, c.first.guardFn
	}
	lastTarget := c.last.target
	if c.setter != nil {
		lastTarget = c.setter.target
	}
	return f.unobserved(firstTarget, firstGuard, lastTarget, c.guard, c.last.guardFn)
}
