package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ValueMethod keeps the usual native signature for ordinary calls and images.
// Only a verified field read, method call and matching write may use update.
type ValueMethod struct {
	fn     any
	mirror reflect.Type
	update fieldUpdate
}

type fieldUpdate func(*hostLeaf, []Slot, *anyField, *Slot, vm.Poll) (bool, any)

// Only a matching typed adapter can receive a pending mirror. Ordinary
// arguments, including the second operand, always take a value snapshot.
func receiverValue[T any](x any) T {
	if c, ok := x.(*valueCell[T]); ok {
		return c.value
	}
	return unboxValue[T](x)
}

func unboxValue[T any](x any) T {
	if x == nil {
		var zero T
		return zero
	}
	return x.(T)
}

func ValueGetter[T, R any](get func(T) R, put func(CallFrame, int, R)) any {
	if get == nil || put == nil {
		return HostSpec{}
	}
	spec := HostFunc[func(any) R](func(f CallFrame) {
		v := receiverValue[T](f.Any(0))
		f.site.ArgCount = 0
		put(f, 0, get(v))
	})
	return ValueMethod{fn: spec, mirror: reflect.TypeFor[*valueCell[T]]()}
}

func ValueQuery[T, A, R any](fn func(T, A) R) any {
	if fn == nil {
		return HostSpec{}
	}
	native := func(x any, y A) R {
		if c, ok := x.(*valueCell[T]); ok {
			return fn(c.value, y)
		}
		return fn(unboxValue[T](x), y)
	}
	return ValueMethod{fn: native, mirror: reflect.TypeFor[*valueCell[T]]()}
}

func ValueUpdate[T, A any](op func(T, A) T) any {
	if op == nil {
		return HostSpec{}
	}
	native := func(x any, y A) any { return op(unboxValue[T](x), y) }
	// Interface receivers can change dynamic type, including an untyped nil.
	// Keep the ordinary adapter unless the receiver has a concrete value layout.
	if k := reflect.TypeFor[T]().Kind(); k != reflect.Struct && k != reflect.Array {
		return native
	}
	var change func(T, *Slot) T
	switch fn := any(op).(type) {
	case func(T, int) T:
		change = func(v T, y *Slot) T { return fn(v, y.I) }
	case func(T, any) T:
		change = func(v T, y *Slot) T { return fn(v, y.X) }
	default:
		return native
	}
	return ValueMethod{fn: native, update: func(p *hostLeaf, args []Slot, field *anyField, y *Slot, poll vm.Poll) (bool, any) {
		c, ok := field.observer.(*valueCell[T])
		if !ok || c.unpack != nil {
			return false, nil
		}
		var value T
		if field.value.Kind == storage.ViewKind {
			value = c.value
		} else if field.value.X != nil {
			value, ok = field.value.X.(T)
			if !ok {
				return false, nil
			}
		}
		next := change(value, y)
		if poll.Stopped() {
			return true, nil
		}
		// Reentry can promote the mirror or replace the record. Return an already
		// computed result to the normal store in that case. Never replay the call.
		dst := storage.ScriptCell(&args[p.store.src], p.store.field)
		if dst == nil || dst.Kind != storage.ViewKind || dst.X != field || c.unpack != nil {
			return true, next
		}
		c.value = next
		// An ordinary read during the call may have materialized a snapshot.
		if field.value.Kind != storage.ViewKind {
			field.value = storage.View(c)
		}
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
