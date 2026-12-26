// Package storage manages addressable slots and their value snapshots.
// Record writes preserve existing fields. Array writes preserve any views
// of the destination's backing memory.
package storage

import "github.com/joeykchen/ixgo2/internal/vm"

type Slot = vm.Value

// Stack frames and composite templates count slots. Scalar containers
// instead bound their element count.
const (
	MaxSlots    = 1 << 20
	MaxElements = 1 << 22
)

// The Go backend reserves this extension tag for live cells. The tag is
// never copied out by a load, or stored on ordinary boxed interface values.
const ViewKind vm.Kind = 128

// A cell can use native storage while preserving its VM address.
type Cell interface {
	LoadSlot() Slot
	StoreSlot(Slot)
}

// Mark live storage only when a cell first exposes its backing memory.
// Ordinary fields (including host values of arbitrary types) take no
// interface assertion on load or store.
func View(cell Cell) Slot { return Slot{Kind: ViewKind, X: cell} }

func NewView(cell Cell) *Slot { v := View(cell); return &v }

func Load(dst, src *Slot) { *dst = Read(*src) }

func Read(v Slot) Slot {
	if cell := viewCell(v); cell != nil {
		return cell.LoadSlot()
	}
	return v
}

func Store(dst *Slot, v Slot) { StoreSlot(dst, &v) }

// Pass addressable results directly to avoid copying a full slot on each
// host write. Preserve live backing storage when replacing a record.
func StoreSlot(dst, src *Slot) {
	if cell := viewCell(*dst); cell != nil {
		cell.StoreSlot(*src)
	} else if x, ok := dst.X.(Fields); ok {
		Assign(x, src.X.(Fields))
	} else {
		*dst = *src
	}
}

func viewCell(v Slot) Cell {
	if v.Kind != ViewKind {
		return nil
	}
	return v.X.(Cell)
}

// Resolve both offsets on every access. The owning record may have
// been replaced since an earlier access or suspension.
func ScriptCell(addr *Slot, field uint16) *Slot {
	p, ok := addr.X.(*Slot)
	if !ok || addr.I < 0 {
		return nil
	}
	p = FieldCell(p, addr.I)
	if p == nil {
		return nil
	}
	return FieldCell(p, int(field))
}

// FieldCell resolves a one-based record field. Zero denotes the parent itself.
func FieldCell(parent *Slot, index int) *Slot {
	if index == 0 {
		return parent
	}
	return &parent.X.(Fields)[index-1]
}

// Only scalar cells allow bypassing Store on writes.
func PlainCell(addr *Slot, field uint16) *Slot {
	p := ScriptCell(addr, field)
	if p == nil || p.X != nil {
		return nil
	}
	return p
}

// A one-element slice shares the scalar's address from its first use.
type Word interface{ int | byte | uint64 }

type Scalar[T Word] [1]T

func (s *Scalar[T]) LoadSlot() Slot { return Slot{I: int(s[0])} }

func (s *Scalar[T]) StoreSlot(v Slot) { s[0] = T(v.I) }

func (s *Scalar[T]) Address() any { return &s[0] }
