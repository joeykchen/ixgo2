package engine

import (
	"errors"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// InstanceBinding preserves the plain native signature across bytecode links.
type InstanceBinding interface {
	instanceBinding() (reflect.Type, *hostBinding)
}

type InstanceFunc[Sig any] struct{ key *hostBinding }

func NewInstanceFunc[Sig any](fallback Sig) InstanceFunc[Sig] {
	if reflect.TypeFor[Sig]().Kind() == reflect.Func && !reflect.ValueOf(fallback).IsNil() {
		return InstanceFunc[Sig]{&hostBinding{local: Adapt(fallback).Call}}
	}
	return InstanceFunc[Sig]{}
}

func (f InstanceFunc[Sig]) instanceBinding() (reflect.Type, *hostBinding) {
	return reflect.TypeFor[Sig](), f.key
}

// Set changes this instance only. A nil function restores the fallback.
// Call it before initialization or while the instance is idle.
func (f InstanceFunc[Sig]) Set(i *Instance, fn Sig) error {
	if i == nil || f.key == nil || f.key.local == nil {
		return errors.New("ixgo2: invalid instance function or instance")
	}
	if reflect.ValueOf(fn).IsNil() {
		if i.process != nil {
			delete(i.process.locals, f.key)
		}
		return nil
	}
	if i.process == nil {
		i.process = new(processState)
	}
	if i.process.locals == nil {
		i.process.locals = make(map[*hostBinding]adapter)
	}
	i.process.locals[f.key] = Adapt(fn).Call
	return nil
}

func (p *HostCallPlan) callInstance(i *Instance, r []Slot, d Reg) {
	if p.output {
		p.print(i, r, d)
		return
	}
	if p.binding == processGetenv.key {
		r[d] = vm.Str(i.getenv(r[p.X].Text()))
		return
	}
	var fn adapter
	if i.process != nil {
		fn = i.process.locals[p.binding]
	}
	if fn == nil {
		fn = p.binding.local
	}
	fn(r, d, p.X, p.Y)
}
