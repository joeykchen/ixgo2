package engine

func borrowField(f *Func, field *Slot, scratchIdx int) (*Slot, bool) {
	if field.Kind == viewKind {
		if a, ok := field.X.(*anyField); ok {
			return &a.value, false
		}
		f.state.hostScratch[scratchIdx] = field.X.(storageCell).load()
		return &f.state.hostScratch[scratchIdx], true
	}
	return field, false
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
		return borrowCell(src, op.field), false
	}
	if op.guard != nil || op.unboxField != 0 {
		if field := op.project(f.state.Instance, src, left); field != nil {
			return borrowField(f, field, scratchIdx)
		}
	}
	return src, false
}

func assignSlot(dst, src *Slot) {
	if src.X == nil && src.Text == "" {
		dst.I, dst.F, dst.B, dst.Kind = src.I, src.F, src.B, src.Kind
	} else {
		*dst = *src
	}
}

func clearSlot(d *Slot) {
	if d.X != nil || d.Text != "" {
		*d = Slot{}
	} else {
		d.I, d.F, d.B, d.Kind = 0, 0, false, 0
	}
}

// The fused OpWriteRef is a separate script instruction. A host may
// abort the instance before it runs.
func (p *hostLeaf) writeBack(f *Func, args []Slot, pc *int, val *Slot) {
	if f.state.Instance.interrupt.Stopped() {
		return
	}
	*pc = int(p.store.pc)
	addr := &args[p.store.src]
	if dst := scriptCell(addr, p.store.field); dst != nil {
		storeSlot(dst, val)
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
		if x := borrowCell(&args[a[0].src], a[0].field); x != nil {
			*pc = p.hostPC
			p.Bound.Triple(&caller[dst], x, &args[a[1].src], &args[a[2].src])
			return
		}
	case tripleRead01:
		*pc = int(a[0].pc)
		if x := borrowCell(&args[a[0].src], a[0].field); x != nil {
			*pc = int(a[1].pc)
			if y := borrowCell(&args[a[1].src], a[1].field); y != nil {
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
				out := &f.state.hostScratch[3]
				if p.store.pc == 0 {
					out = &caller[dst]
				}
				*pc = p.hostPC
				b.Pair(out, x, y)
				if s0 {
					f.state.hostScratch[0] = Slot{}
				}
				if s1 {
					f.state.hostScratch[1] = Slot{}
				}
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
					if s0 {
						f.state.hostScratch[0] = Slot{}
					}
					if s1 {
						f.state.hostScratch[1] = Slot{}
					}
					if s2 {
						f.state.hostScratch[2] = Slot{}
					}
					return
				}
				if s0 {
					f.state.hostScratch[0] = Slot{}
				}
			}
		}
	}
	var child []Slot
	useScratch := false
	if b := p.Bound; b != nil && b.invoke != nil && p.target.Size <= len(f.state.hostScratch)-4 && !f.state.inHostScratch {
		child = f.state.hostScratch[4 : 4+p.target.Size]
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
			if x := borrowCell(src, arg.field); x != nil {
				assignSlot(d, x)
			} else {
				f.loadRef(d, src, arg.field)
			}
		} else if arg.guard == nil && arg.unboxField == 0 {
			assignSlot(d, src)
		} else if field := arg.project(f.state.Instance, src, left); field != nil {
			loadStorage(d, field)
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
		out := &caller[dst]
		if res.X == nil && res.Text == "" && out.X == nil && out.Text == "" {
			out.I, out.F, out.B, out.Kind = res.I, res.F, res.B, res.Kind
			res.I, res.F, res.B, res.Kind = 0, 0, false, 0
		} else {
			*out = *res
			*res = Slot{}
		}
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
	return scriptCell(recv, s.writeField) != nil
}

func (s *fieldSetter) run(f *Func, recv *Slot, val Slot, left *int, projected bool) bool {
	if s.costNil != 0 && recv.X == nil && recv.I == 0 {
		*left -= s.costNil
		return true
	}
	dst := scriptCell(recv, s.writeField)
	if dst == nil {
		return false
	}
	cost := s.cost
	if !projected {
		if v, ok := f.state.Instance.matchRecord(val.X, s.guard); ok {
			val = readStorage(v.value.X.(Fields)[s.guardField])
		} else {
			cost -= projectionHit - projectionMiss
		}
	}
	*left -= cost
	storeSlot(dst, &val)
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
