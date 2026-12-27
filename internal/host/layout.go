package host

import (
	"fmt"
	"reflect"
)

// Layout records a host signature and any callbacks or returned functions.
// The caller supplies a storage kind K for each accepted Go type.
type Layout[K any] struct {
	Type                 reflect.Type
	In, Out              []K
	Fields               map[int][]K // flat callback input records, in declaration order
	Callbacks, Functions map[int]*Layout[K]
	Exchange             int // result window shared by the host and all its callbacks
}

// LayoutFor validates the signature once, before choosing an adapter.
// Only input callbacks can suspend the caller. Returned functions require
// a direct result window and cannot accompany an input callback.
func LayoutFor[K any](fn reflect.Type, mode Mode, slot func(reflect.Type) (K, bool)) (*Layout[K], error) {
	n := fn.NumIn()
	slots := make([]K, n+fn.NumOut())
	// Bound both windows so append cannot overwrite an adjacent result.
	p := &Layout[K]{Type: fn, In: slots[:n:n], Out: slots[n:]}
	if err := p.fillSlots(mode, true, slot); err != nil {
		return nil, err
	}
	if err := p.fillSlots(mode, false, slot); err != nil {
		return nil, err
	}
	p.Exchange = max(1, len(p.Out))
	for _, cb := range p.Callbacks {
		p.Exchange = max(p.Exchange, len(cb.Out))
	}
	return p, nil
}

func (p *Layout[K]) fillSlots(mode Mode, input bool, slot func(reflect.Type) (K, bool)) error {
	kinds, at, nested := p.Out, p.Type.Out, &p.Functions
	allowFuncs := !mode.static() && len(p.Callbacks) == 0
	if input {
		kinds, at, nested = p.In, p.Type.In, &p.Callbacks
		allowFuncs = mode != Callback
	}
	for i := range kinds {
		arg := at(i)
		if allowFuncs && isHostFunction(arg) {
			child, err := LayoutFor(arg, Callback, slot)
			if err != nil {
				return err
			}
			if *nested == nil {
				*nested = make(map[int]*Layout[K])
			}
			(*nested)[i] = child
		} else if !mode.Accepts(arg, input) {
			return unsupportedHostType(arg)
		}
		if mode == Callback && input && arg.Kind() == reflect.Struct {
			if err := p.fillFields(i, arg, slot); err != nil {
				return err
			}
		}
		var ok bool
		if kinds[i], ok = slot(arg); !ok {
			return unsupportedHostType(arg)
		}
	}
	return nil
}

func (p *Layout[K]) fillFields(index int, t reflect.Type, slot func(reflect.Type) (K, bool)) error {
	fields := make([]K, t.NumField())
	for i := range fields {
		typ := t.Field(i).Type
		var ok bool
		if fields[i], ok = slot(typ); !ok {
			return unsupportedHostType(typ)
		}
	}
	if p.Fields == nil {
		p.Fields = make(map[int][]K)
	}
	p.Fields[index] = fields
	return nil
}

func isHostFunction(t reflect.Type) bool {
	return t.Kind() == reflect.Func && t.PkgPath() == ""
}

func unsupportedHostType(t reflect.Type) error {
	return fmt.Errorf("unsupported host type %v", t)
}
