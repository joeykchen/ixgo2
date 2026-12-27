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

func (op *hostOperand) borrowProjection(f *Func, src *Slot, left *int) *Slot {
	if field := op.project(f.state.Instance, src, left); field != nil {
		return borrowField(f, field)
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
	if p.returnsAny {
		f.state.Instance.restoreOwner(val)
	}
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
	case adapterUpdate:
		if p.updateField(f, args, pc, left, poll) {
			return
		}
		fallthrough
	case adapterBorrow, adapterGetter, adapterTriple:
		b := p.Bound
		x := &args[a[0].src]
		if a[0].pc != 0 {
			*pc = int(a[0].pc)
			x = borrowReceiver(storage.ScriptCell(x, a[0].field), b)
			if x == nil {
				break
			}
		}
		switch p.mode {
		case adapterTriple:
			*pc = p.hostPC
			b.Triple(&caller[dst], x, &args[a[1].src], &args[a[2].src])
			return
		case adapterGetter:
			*pc = p.hostPC
			// Preserve overlapping argument and result slots for the getter.
			child := f.scratch().window[:p.target.Size]
			arg, res := &child[a[0].dst], &child[p.result]
			arg.X = x.X
			b.invoke(CallFrame{regs: child, site: b.Site, layout: b.layout, instance: f.state.Instance})
			caller[dst] = *res
			clearSlot(res)
			arg.X = nil
			return
		}
		if a[0].projected() {
			x = a[0].borrowProjection(f, x, left)
		}
		y := &args[a[1].src]
		if a[1].pc != 0 {
			*pc = int(a[1].pc)
			y = borrowCell(storage.ScriptCell(y, a[1].field))
			if y == nil {
				break
			}
		} else if a[1].projected() {
			y = a[1].borrowProjection(f, y, left)
		}
		switch {
		case b.Triple != nil:
			z := &args[a[2].src]
			if a[2].projected() {
				z = a[2].borrowProjection(f, z, left)
			}
			*pc = p.hostPC
			b.Triple(&caller[dst], x, y, z)
		case p.store.pc != 0:
			out := f.scratch().temp()
			*pc = p.hostPC
			b.Pair(out, x, y)
			p.writeBack(f, args, pc, out, poll)
		default:
			*pc = p.hostPC
			b.Pair(&caller[dst], x, y)
		}
		f.state.hostScratch.release()
		return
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
		b.invoke(CallFrame{regs: child, site: b.Site, layout: b.layout, instance: f.state.Instance})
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

func (f *Func) canRunContext(fn *Function, base, room, left int, parked *bool) bool {
	return left >= 2 && f.canFuse(parked) && !f.inCallback() && f.state.framesLeft() > 0 &&
		base+fn.Size <= MaxSlots && (len(fn.Results) == 0 || fn.Size <= room)
}

// The callback ABI numbers its arguments from zero and reserves a session
// slot before the results. Void calls only need the caller's argument window.
func (f *Func) invokeContextLeaf(top *Frame, target *Function, base int, r []Slot, dst, start Reg) {
	h := target.callbackHost()
	n := len(target.Params)
	args := r[int(start) : int(start)+n]
	if len(target.Results) == 0 {
		h.invokeContext(f.state.Instance, args)
		return
	}
	f.flushCached(top)
	child := f.state.Regs[base : base+target.Size]
	vm.CopyRegisters(child, args)
	results := child[n+1 : n+1+len(target.Results)]
	clear(results)
	h.invokeContext(f.state.Instance, child)
	f.state.Instance.restoreOwners(results, h.layout.Out)
	vm.CopyRegisters(r[dst:], results)
	clear(child)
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
