package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// HostHandle receives a typed nil *T for an automatic result, or an
// addressable *T for XgoAttach. The lookup, check and publication share
// one scheduler turn, even with a one-instruction budget.
func HostHandle(nativeNil any) HostSpec {
	native := reflect.TypeOf(nativeNil).Elem()
	return HostFunc[func(any, any) any](func(f CallFrame) {
		if f.arg(0).X == nil {
			f.SetAny(0, nativeNil)
			return
		}
		box, ok := f.arg(0).X.(*scriptBox)
		if !ok || !box.initialized() || box.typ.Kind != PointerKind || !box.typ.hasView() {
			panic("ixgo2: expected a script handle pointer")
		}
		t := box.typ.Elem
		if !t.hasView() || t.View.PkgPath() != native.PkgPath() || t.View.Name() != native.Name() ||
			t.Kind != Structure || len(t.Fields) != 1 || t.Fields[0].Kind != AnyKind {
			panic("ixgo2: incompatible handle type")
		}
		f.SetAny(0, box.internHandle(*f.arg(1)))
	})
}

func (b *scriptBox) internHandle(handle Slot) *scriptBox {
	i := b.owner
	bind := func() Slot {
		p := b.value
		if p.X != nil {
			dst := stableCell(p)
			if dst == nil {
				panic("ixgo2: expected stable handle storage")
			}
			storage.Store(&dst.X.(Fields)[0], handle)
			return p
		}
		cell := Slot{X: Fields{handle}}
		if q := i.finalizers; q != nil {
			return Slot{X: &heapObject{cell: cell, queue: q.handle}}
		}
		return Slot{X: &cell}
	}
	if handle.X == nil {
		return &scriptBox{i, b.typ, bind()}
	}
	if i.handles == nil {
		i.handles = storage.NewInternPool(internKey, weakenRoot)
	}
	return &scriptBox{i, b.typ, i.handles.Intern(b.typ.ID, hashKey(handle), bind)}
}
