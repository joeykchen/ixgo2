package engine

import (
	"runtime"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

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

func (f *Func) projectFields(r []Slot, in Instruction, code []Instruction, pc, left *int) {
	a, b, c := in.D, in.A, in.B
	owner := r[b].X
	var p *Slot
	if r[b].I != 0 {
		owner = fieldOwner{owner, r[b].I}
	} else if p, _ = owner.(*Slot); p == nil {
		_ = f.location(r[b], 0).X
		r[a] = fieldAddress(r[b], int(c)-1)
		return
	}
	putFieldAddr(&r[a], owner, c)
	// Reuse the record only for fields of the same untouched
	// pointer. Offset zero reads the whole record, as in (&p.X, *p).
	if p == nil || a == b {
		return
	}
	rec, ok := p.X.(Fields)
	if !ok {
		return
	}
	for *left > 0 {
		next := code[*pc]
		if next.A != b || next.B == 0 || next.D == b ||
			(next.Op != OpReadRef && next.Op != OpFieldAddr) {
			break
		}
		*pc++
		*left--
		if next.Op == OpFieldAddr {
			putFieldAddr(&r[next.D], owner, next.B)
		} else if src := &rec[next.B-1]; src.Kind == storage.ViewKind {
			storage.Load(&r[next.D], src)
		} else {
			moveSlot(&r[next.D], src)
		}
	}
}
