package engine

import "github.com/joeykchen/ixgo2/internal/engine/storage"

// The compiler gives each native handle method an ordinary named entry.
// Specialize only the canonical getter, adapter and return sequence. A custom
// accessor, a callback or an override can still use the original frame.
func (fn *Function) planHostMethod() *hostLeaf {
	body := fn.Code
	site := &fn.CallPlans[0]
	if fn.BodyEnd != 2 || len(body) < 3 || body[2].Op != OpReturn || fn.Memo || len(fn.Captures) != 0 || len(fn.Literals) != 0 ||
		body[0].Op != OpCall || body[0].B != 0 || body[0].D != 0 ||
		len(fn.Params) == 0 || fn.Params[0] != PointerKind || site.X != 0 ||
		site.In != len(fn.Params) || site.In == 2 && site.Y != 1 || fn.Size > len(hostScratch{}.window) {
		return nil
	}
	getter := fn.Module.code.Funcs[body[0].A]
	path, cost := getter.guardedHandle()
	if path == nil {
		return nil
	}
	p := newHostLeaf(fn, 3+cost)
	if !p.bindAdapter(1, body[2].D, len(fn.Results)) {
		return nil
	}
	p.guardFn, p.path, p.projectCost = getter, path, cost
	p.frames++
	p.size += getter.Size
	return new(p)
}

// Read the current cell on every call. Nil receivers, uninitialized storage
// and externally backed cells all need the original script getter.
func attachedHandle(addr *Slot, path []Reg) *Slot {
	cell := addr
	if len(path) > 0 {
		cell = storage.ScriptCell(addr, 0)
		if cell == nil {
			return nil
		}
	}
	for _, field := range path {
		rec, ok := cell.X.(Fields)
		if !ok || field == 0 || int(field) > len(rec) {
			return nil
		}
		cell = &rec[field-1]
	}
	if cell.Kind() == storage.ViewKind || cell.X == nil {
		return nil
	}
	return cell
}

func (p *hostLeaf) invokeMethod(f *Func, recv *Slot, args, dst []Slot) {
	fn := p.target
	child := f.scratch().window[:fn.Size]
	child[0] = *recv
	copy(child[1:len(fn.Params)], args[1:])
	p.invokeWindow(f.state.Instance, child)
	switch n := len(fn.Results); n {
	case 0:
	case 1:
		dst[0] = child[p.result]
	default:
		copy(dst[:n], child[p.result:][:n])
	}
	if p.returnsAny {
		f.state.Instance.restoreOwners(dst, fn.Results)
	}
	clear(child)
}
