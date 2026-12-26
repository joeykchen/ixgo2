package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// borrowCell is for immediate reads only. A watched interface always has
// a current value, whereas other views may compute their value on demand.
func borrowCell(p *Slot) *Slot { return borrowReceiver(p, nil) }

func borrowReceiver(cell *Slot, binding *hostBinding) *Slot {
	if cell == nil || cell.Kind != storage.ViewKind {
		return cell
	}
	a, ok := cell.X.(*anyField)
	if !ok {
		return nil
	}
	if a.value.Kind == storage.ViewKind && binding != nil && binding.mirror == reflect.TypeOf(a.value.X) {
		return &a.value
	}
	return a.snapshot()
}

// A bound Func cannot run two adapters concurrently. Use one window for
// direct operands and their pending result, or the generic adapter frame.
type hostScratch struct {
	window [12]Slot
	used   int
}

// Only adapters which need a temporary slot or a child window pay for it.
func (f *Func) scratch() *hostScratch {
	if f.state.hostScratch == nil {
		f.state.hostScratch = new(hostScratch)
	}
	return f.state.hostScratch
}

func (s *hostScratch) temp() *Slot {
	v := &s.window[s.used]
	s.used++
	return v
}

// The direct path owns a prefix of the window. On interruption the
// adapter may also have written a sparse generic frame.
func (s *hostScratch) abort() {
	if s != nil {
		*s = hostScratch{}
	}
}

func (s *hostScratch) release() {
	if s != nil {
		for j := range s.used {
			clearSlot(&s.window[j])
		}
		s.used = 0
	}
}

func borrowField(f *Func, field *Slot) *Slot {
	if p := borrowCell(field); p != nil {
		return p
	}
	dst := f.scratch().temp()
	storage.Load(dst, field)
	return dst
}

// Both borrowed operands and copied arguments were charged for a hit.
// A failed type assertion forwards the original argument at the lower cost.
func (op hostOperand) project(i *Instance, src *Slot, refund *int) *Slot {
	if op.unboxField != 0 {
		return &src.X.(Fields)[op.unboxField-1]
	}
	if v, ok := i.matchRecord(src.X, op.guard); ok {
		return &v.value.X.(Fields)[op.guardField]
	}
	*refund += projectionHit - projectionMiss
	return nil
}

func (op hostOperand) borrow(f *Func, args []Slot, pc, left *int, b *hostBinding) *Slot {
	src := &args[op.src]
	if op.pc != 0 {
		*pc = int(op.pc)
		return borrowReceiver(storage.ScriptCell(src, op.field), b)
	}
	if op.projected() {
		if field := op.project(f.state.Instance, src, left); field != nil {
			return borrowField(f, field)
		}
	}
	return src
}

// Scalar paths need not write through the GC barrier.
func clearSlot(s *Slot) {
	if s.X == nil && s.Text == "" {
		s.I, s.F, s.B, s.Kind = 0, 0, false, 0
	} else {
		*s = Slot{}
	}
}

func assignSlot(dst, src *Slot) {
	if src.X == nil && src.Text == "" {
		dst.I, dst.F, dst.B, dst.Kind = src.I, src.F, src.B, src.Kind
	} else {
		*dst = *src
	}
}

// The fused OpWriteRef is a separate script instruction. A host may
// abort the instance before it runs.
func (p *hostLeaf) writeBack(f *Func, args []Slot, pc *int, val *Slot, poll *vm.Poll) {
	if poll.Stopped() {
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
func (p *hostLeaf) invoke(f *Func, base int, args, caller []Slot, dst Reg, pc, left *int, poll *vm.Poll) {
	a := p.args
	switch p.mode {
	case adapterGetter:
		// A typed getter consumes only the interface payload. Keep the original
		// register numbers for the setter, including overlapping input and result.
		b := p.Bound
		*pc = int(a[0].pc)
		x := borrowReceiver(storage.ScriptCell(&args[a[0].src], a[0].field), b)
		if x == nil {
			break
		}
		child := f.scratch().window[:p.target.Size]
		arg, res := &child[a[0].dst], &child[p.result]
		arg.X = x.X
		*pc = p.hostPC
		b.invoke(CallFrame{regs: child, site: b.Site, layout: b.layout})
		caller[dst] = *res
		clearSlot(res)
		arg.X = nil
		return
	case adapterUpdate:
		if p.updateField(f, args, pc, left, poll) {
			return
		}
	case tripleDirect:
		*pc = p.hostPC
		p.Bound.Triple(&caller[dst], &args[a[0].src], &args[a[1].src], &args[a[2].src])
		return
	case tripleRead:
		*pc = int(a[0].pc)
		x := borrowCell(storage.ScriptCell(&args[a[0].src], a[0].field))
		if x == nil {
			break
		}
		y := &args[a[1].src]
		if a[1].pc != 0 {
			*pc = int(a[1].pc)
			y = borrowCell(storage.ScriptCell(y, a[1].field))
			if y == nil {
				break
			}
		}
		*pc = p.hostPC
		p.Bound.Triple(&caller[dst], x, y, &args[a[2].src])
		return
	}
	// A direct pair or triple reaches this point only after a failed
	// borrow. Skip the generic borrow attempt and copy the arguments.
	if b := p.Bound; b != nil && (p.mode == adapterGeneric || p.mode == adapterUpdate) {
		if b.Pair != nil && a[1].pc == 0 {
			if x := a[0].borrow(f, args, pc, left, b); x != nil {
				y := a[1].borrow(f, args, pc, left, nil)
				var out *Slot
				if p.store.pc == 0 {
					out = &caller[dst]
				} else {
					out = f.scratch().temp()
				}
				*pc = p.hostPC
				b.Pair(out, x, y)
				if p.store.pc != 0 {
					p.writeBack(f, args, pc, out, poll)
				}
				f.state.hostScratch.release()
				return
			}
		} else if b.Triple != nil && p.store.pc == 0 && a[2].pc == 0 && (a[1].pc == 0 || !a[0].projected()) {
			// A later failed borrow must not repeat a projection or its refund.
			if x := a[0].borrow(f, args, pc, left, b); x != nil {
				if y := a[1].borrow(f, args, pc, left, nil); y != nil {
					z := a[2].borrow(f, args, pc, left, nil)
					*pc = p.hostPC
					b.Triple(&caller[dst], x, y, z)
					f.state.hostScratch.release()
					return
				}
				f.state.hostScratch.release()
			}
		}
	}
	var child []Slot
	if b := p.Bound; b != nil && b.invoke != nil && p.target.Size <= len(f.state.hostScratch.window) {
		child = f.scratch().window[:p.target.Size]
	} else {
		f.flushTopCache()
		child = f.state.Regs[base+p.size-p.target.Size : base+p.size]
	}
	// Reads precede guards in bytecode, even when argument order differs.
	// On a read fault restore refunds all guards, including misses.
	var refund int
	for i, arg := range a {
		d, src := &child[arg.dst], &args[arg.src]
		if arg.pc != 0 {
			*pc = int(arg.pc)
			cell := storage.ScriptCell(src, arg.field)
			var b *hostBinding
			if i == 0 {
				b = p.Bound
			}
			if v := borrowReceiver(cell, b); v != nil {
				assignSlot(d, v)
			} else {
				f.loadIndirect(d, src, arg.field, cell)
			}
		} else if !arg.projected() {
			assignSlot(d, src)
		} else if field := arg.project(f.state.Instance, src, &refund); field != nil {
			storage.Load(d, field)
		} else {
			*d = *src
		}
	}
	*left += refund
	*pc = p.hostPC
	if b := p.Bound; b != nil && b.invoke != nil {
		b.invoke(CallFrame{regs: child, site: b.Site, layout: b.layout})
	} else {
		h := &p.target.Calls[0]
		h.Invoke(child, p.result, h.X, h.Y)
	}
	// A window can be much wider than its arguments. Release just the
	// result and argument slots, including when they overlap.
	var store Slot
	if p.store.pc != 0 {
		store = child[p.result]
		clearSlot(&child[p.result])
	} else if len(p.target.Results) != 0 {
		caller[dst] = child[p.result]
		clearSlot(&child[p.result])
	}
	for _, arg := range a {
		clearSlot(&child[arg.dst])
	}
	if p.store.pc != 0 {
		p.writeBack(f, args, pc, &store, poll)
	}
}

// Only a fault needs the skipped frames. They contain no deferred work.
func (p *hostLeaf) restore(f *Func, pc int) int {
	parent := f.state.top()
	base := parent.childBase()
	if p.forward != 0 {
		wrapper := parent.Fn.Module.code.Funcs[parent.Fn.Code[parent.PC-1].A]
		f.state.Frames = append(f.state.Frames, Frame{Fn: wrapper, Base: base, PC: p.forward})
		base += wrapper.Size
	}
	f.state.Frames = append(f.state.Frames, Frame{Fn: p.target, Base: base})
	return p.refund(pc)
}

// Faults and cancellation both skip the instructions after pc.
// Only faults need to restore the skipped frames.
func (p *hostLeaf) refund(pc int) int {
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
