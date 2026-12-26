package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ValueMethod keeps the usual native signature for ordinary calls and images.
// Only a verified field read, method call and matching write may use update.
type ValueMethod struct {
	fn     any
	update fieldUpdate
}

type fieldUpdate func(*hostLeaf, []Slot, *anyField, *Slot, vm.Poll) (bool, any)

func receiverValue[T any](x any) T {
	if x == nil {
		var zero T
		return zero
	}
	return x.(T)
}

// ValueGetter passes a value copy to the getter. An internal mirror is never
// exposed through the normal host interface or a script register.
func ValueGetter[T, R any](get func(T) R, put func(CallFrame, int, R)) any {
	spec := HostFunc[func(any) R](func(f CallFrame) {
		x := f.arg(0)
		var v T
		if c, ok := x.X.(*valueCell[T]); x.Kind == storage.ViewKind && ok {
			v = c.value
		} else if x.Kind == storage.ViewKind {
			v = receiverValue[T](storage.Read(*x).X)
		} else {
			v = receiverValue[T](f.Any(0))
		}
		f.site.ArgCount = 0
		put(f, 0, get(v))
	})
	return ValueMethod{fn: spec}
}

func ValueQuery[T, A, R any](fn func(T, A) R) any {
	return ValueMethod{fn: func(x any, y A) R {
		if c, ok := x.(*valueCell[T]); ok {
			return fn(c.value, y)
		}
		return fn(receiverValue[T](x), y)
	}}
}

func ValueUpdate[T, A any](op func(T, A) T) any {
	native := func(x any, y A) any {
		return op(receiverValue[T](x), y)
	}
	var arg func(*Slot) A
	switch any(native).(type) {
	case func(any, int) any:
		arg = func(y *Slot) A { return any(y.I).(A) }
	case func(any, any) any:
		arg = func(y *Slot) A {
			if y.X == nil {
				var z A
				return z
			}
			return y.X.(A)
		}
	default:
		return native
	}
	return ValueMethod{native, func(p *hostLeaf, args []Slot, field *anyField, y *Slot, poll vm.Poll) (bool, any) {
		c, ok := field.observer.(*valueCell[T])
		if !ok || c.unpack != nil {
			return false, nil
		}
		if field.value.Kind != storage.ViewKind && field.value.X != nil {
			if _, ok := field.value.X.(T); !ok {
				return false, nil
			}
		}
		next := op(c.value, arg(y))
		if poll.Stopped() {
			return true, nil
		}
		// A reentrant call may have promoted the mirror to a shared pointer or
		// replaced the record. Finish the original store, never run the method twice.
		dst := storage.ScriptCell(&args[p.store.src], p.store.field)
		if dst == nil || dst.Kind != storage.ViewKind || dst.X != field || c.unpack != nil {
			return true, next
		}
		c.value = next
		field.value = storage.View(c)
		return true, nil
	}}
}

func (p *hostLeaf) updateField(f *Func, args []Slot, pc, left *int, poll *vm.Poll) bool {
	a, b := p.args[0], p.args[1]
	*pc = int(a.pc)
	cell := storage.ScriptCell(&args[a.src], a.field)
	if cell == nil || cell.Kind != storage.ViewKind {
		return false
	}
	field, ok := cell.X.(*anyField)
	if !ok || field.observer == nil {
		return false
	}
	y := &args[b.src]
	var refund int
	if b.projected() {
		if v := b.project(f.state.Instance, y, &refund); v != nil {
			y = v
		}
	}
	if y.Kind == storage.ViewKind || !directHostAny(y.X) {
		return false
	}
	*pc = p.hostPC
	*left += refund
	done, box := p.Bound.update(p, args, field, y, *poll)
	if !done {
		*left -= refund
		return false
	}
	if box != nil {
		p.writeBack(f, args, pc, &Slot{X: box}, poll)
	}
	return true
}
