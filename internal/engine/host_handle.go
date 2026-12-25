package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// HostHandle receives a typed nil *T for an automatic result, or an
// addressable *T for XgoAttach. The lookup, check and publication share
// one scheduler turn, even with a one-instruction budget.
func HostHandle(path, name string) HostSpec {
	return HostFunc[func(any, any) any](func(f CallFrame) {
		box, ok := f.arg(0).X.(*scriptBox)
		if !ok || !box.initialized() || box.typ.Kind != PointerKind || !box.typ.hasView() {
			panic("ixgo2: expected a script handle pointer")
		}
		t := box.typ.Elem
		if !t.hasView() || t.View.PkgPath() != path || t.View.Name() != name || t.Kind != Structure || len(t.Fields) != 1 || t.Fields[0].Kind != AnyKind {
			panic("ixgo2: incompatible handle type")
		}
		f.SetAny(0, box.internHandle(*f.arg(1)))
	})
}

func (b *scriptBox) internHandle(handle Slot) *scriptBox {
	i := b.owner
	p := b.value
	if i.handles == nil {
		i.handles = storage.NewInternPool(internKey, weakenRoot)
	}
	var key any
	if handle.X != nil {
		key = hashKey(handle)
		if old := i.handles.Find(b.typ.ID, key); old.X != nil {
			return &scriptBox{i, b.typ, old}
		}
	}
	if p.X == nil {
		cell := Slot{X: Fields{handle}}
		if q := i.finalizers; q != nil {
			p = Slot{X: &heapObject{cell: cell, queue: q.handle}}
		} else {
			p = Slot{X: &cell}
		}
	} else {
		dst := stableCell(p)
		if dst == nil {
			panic("ixgo2: expected stable handle storage")
		}
		storage.Store(&dst.X.(Fields)[0], handle)
	}
	if handle.X != nil {
		i.handles.Add(b.typ.ID, key, p)
	}
	return &scriptBox{i, b.typ, p}
}
