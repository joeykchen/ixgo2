package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// Scalar is a built-in Go value that can be shared with a script by address.
type Scalar interface {
	integral | bool | string | float32 | float64 | complex64 | complex128
}

// Pointer passes a native scalar by address. The script may retain the
// address after the call returns. Serialize access with the instance.
func Pointer[T Scalar](x *T) Value { return pointerArgument(x) }

// AnyPointer shares an *any with a script under the same rules as Pointer.
func AnyPointer(x *any) Value { return pointerArgument(x) }

func pointerArgument(x any) Value { return Value{Slot{X: x}, HostPointer} }

func (v Value) isPointer(t reflect.Type) bool {
	return v.k == HostPointer && reflect.TypeOf(v.slot.X) == t
}

// Register addresses have a nil owner and a negative offset.
func nilAddress(addr Slot) bool { return addr.X == nil && addr.I == 0 }

type nilPointerError struct{}

func (nilPointerError) Error() string {
	return "runtime error: invalid memory address or nil pointer dereference"
}

func (nilPointerError) RuntimeError() {}

// A nil pointer boxed as a native value still uses the script panic format.
// Match exact types, leaving host-defined pointers and records alone.
func nilHostPointer(v any) bool {
	switch v.(type) {
	case *bool, *string, *any,
		*int, *int8, *int16, *int32, *int64,
		*uint, *uint8, *uint16, *uint32, *uint64, *uintptr,
		*float32, *float64, *complex64, *complex128:
		return reflect.ValueOf(v).IsNil()
	}
	return false
}

// Keep nested paths comparable without tying addresses to an old backing
// record. Assigning a replacement to an ancestor preserves field identity.
type fieldOwner struct {
	root   any
	offset int
}

// Nested fields keep the path from the owning cell even after assignment.
func fieldAddress(base Slot, index int) Slot {
	owner := base.X
	if r, ok := owner.(recordWrapper); ok {
		return Slot{X: r.root, I: r.offset}
	}
	// Host records have flat, exported scalar fields. Their addresses
	// must match independently returned Go pointers, including weak keys.
	if r, ok := owner.(*nativeRecord); ok {
		return Slot{X: r.ptr.Elem().Field(index).Addr().Interface()}
	}
	if base.I != 0 {
		owner = fieldOwner{owner, base.I}
	}
	return Slot{X: owner, I: index + 1}
}

func resolvePointer(regs []Slot, root any, offset int) *Slot {
	if offset < 0 {
		return &regs[-offset-1]
	}
	var p *Slot
	switch owner := root.(type) {
	case *Slot:
		p = owner
	case *heapObject:
		p = &owner.cell
	case *nativeRecord:
		p = &owner.cell
	case recordWrapper:
		p = &Slot{X: Fields{*resolvePointer(regs, owner.root, owner.offset)}}
	case fieldOwner:
		p = resolvePointer(regs, owner.root, owner.offset)
	}
	return storage.FieldCell(p, offset)
}

func (f *Func) location(addr Slot, field Reg) *Slot {
	return storage.FieldCell(resolvePointer(f.state.Regs, addr.X, addr.I), int(field))
}

func (f *Func) loadRef(dst, addr *Slot, field Reg) {
	cell := storage.ScriptCell(addr, field)
	if p := borrowCell(cell); p != nil {
		moveSlot(dst, p)
	} else {
		f.loadIndirect(dst, addr, field, cell)
	}
}

// A failed borrow can still denote a live script view. Reuse the resolved
// cell so neither the VM nor a host argument has to walk the fields again.
func (f *Func) loadIndirect(dst, addr *Slot, field Reg, cell *Slot) {
	if cell != nil {
		storage.Load(dst, cell)
	} else {
		*dst = f.readRef(*addr, field)
	}
}

func (f *Func) readRef(addr Slot, field Reg) Slot {
	switch p := addr.X.(type) {
	case projectedPointer:
		return f.readRef(p.cell(), field)
	case *struct{}:
		return Slot{X: Fields{}}
	case *any:
		return Slot{X: *p}
	case *float64:
		return Slot{F: *p}
	case *int:
		return Slot{I: *p}
	case *string:
		return Slot{Text: *p}
	case *byte:
		return Slot{I: int(*p)}
	case *bool:
		return Slot{B: *p}
	case *float32:
		return Slot{F: float64(*p)}
	case *complex64:
		return ComplexSlot(complex128(*p))
	case *complex128:
		return ComplexSlot(*p)
	case *int8:
		return Slot{I: int(*p)}
	case *int16:
		return Slot{I: int(*p)}
	case *int32:
		return Slot{I: int(*p)}
	case *int64:
		return Slot{I: int(*p)}
	case *uint:
		return Slot{I: int(*p)}
	case *uint16:
		return Slot{I: int(*p)}
	case *uint32:
		return Slot{I: int(*p)}
	case *uint64:
		return Slot{I: int(*p)}
	case *uintptr:
		return Slot{I: int(*p)}
	default:
		return storage.Read(*f.location(addr, field))
	}
}

func (f *Func) writeRef(addr Slot, field Reg, value Slot) {
	switch p := addr.X.(type) {
	case projectedPointer:
		f.writeRef(p.cell(), field, value)
	case *struct{}:
		*p = struct{}{}
	case *any:
		*p = value.X
	case *float64:
		*p = value.F
	case *int:
		*p = value.I
	case *string:
		*p = value.Text
	case *byte:
		*p = byte(value.I)
	case *bool:
		*p = value.B
	case *float32:
		*p = float32(value.F)
	case *complex64:
		*p = complex64(readComplex(&value))
	case *complex128:
		*p = readComplex(&value)
	case *int8:
		*p = int8(value.I)
	case *int16:
		*p = int16(value.I)
	case *int32:
		*p = int32(value.I)
	case *int64:
		*p = int64(value.I)
	case *uint:
		*p = uint(value.I)
	case *uint16:
		*p = uint16(value.I)
	case *uint32:
		*p = uint32(value.I)
	case *uint64:
		*p = uint64(value.I)
	case *uintptr:
		*p = uintptr(value.I)
	default:
		storage.Store(f.location(addr, field), value)
	}
}

// GlobalAddr returns a live native pointer to a script scalar or primitive
// slice. Enable ExposeMethods and serialize all access with the instance.
// Named types use the same underlying representations as Value.Int etc.
func (i *Instance) GlobalAddr(name string) (any, bool) {
	if i == nil || i.program == nil || i.program.code.Symbols == nil {
		return nil, false
	}
	g, ok := i.program.lookupGlobal(name)
	if !ok {
		return nil, false
	}
	p := &i.globals[g.Index]
	addr := g.Kind.globalAddress(p)
	if addr == nil {
		return nil, false
	}
	// Passing this pointer back to the same instance must recover &Global.
	// Keep the script address stable even in map keys created during init.
	if g.Kind.IsScalar() {
		if i.addresses == nil {
			i.addresses = map[any]*Slot{}
		}
		i.addresses[addr] = p
	}
	return addr, true
}

// Inline fields have a stable address. Other supported kinds share a
// lazily allocated view through all subsequent script assignments.
func (k Kind) globalAddress(p *Slot) any {
	switch k {
	case Integer:
		return &p.I
	case Floating:
		return &p.F
	case Boolean:
		return &p.B
	}
	if !k.IndirectGlobal() {
		return nil
	}
	cell, ok := p.X.(*globalView)
	if !ok {
		val := reflect.ValueOf(Value{storage.Read(*p), k}.underlyingValue())
		cell = &globalView{v: reflect.New(val.Type()).Elem(), k: k}
		cell.v.Set(val)
		*p = storage.View(cell)
	}
	return cell.v.Addr().Interface()
}

// IndirectGlobal reports whether address exposure requires a storage view.
func (k Kind) IndirectGlobal() bool {
	if k.IsSlice() {
		return k.Sequence().Elem.IsScalar()
	}
	return k.IsScalar() && k != Integer && k != Floating && k != Boolean
}

type globalView struct {
	v reflect.Value
	k Kind
}

func (c *globalView) LoadSlot() Slot {
	if c.k.IsSlice() {
		return Slot{X: c.v.Interface()}
	}
	return scalarSlot(c.v)
}

func (c *globalView) StoreSlot(s Slot) {
	c.v.Set(reflect.ValueOf(Value{s, c.k}.underlyingValue()))
}
