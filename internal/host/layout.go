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
	p := &Layout[K]{Type: fn, In: make([]K, fn.NumIn()), Out: make([]K, fn.NumOut())}
	if err := p.fillSlots(mode, true, p.In, fn.In, &p.Callbacks, slot); err != nil {
		return nil, err
	}
	if err := p.fillSlots(mode, false, p.Out, fn.Out, &p.Functions, slot); err != nil {
		return nil, err
	}
	p.Exchange = max(1, len(p.Out))
	for _, cb := range p.Callbacks {
		p.Exchange = max(p.Exchange, len(cb.Out))
	}
	return p, nil
}

func (p *Layout[K]) fillSlots(mode Mode, input bool, kinds []K, at func(int) reflect.Type, nested *map[int]*Layout[K], slot func(reflect.Type) (K, bool)) error {
	allowFuncs := input && mode != Callback || !input && !mode.static() && len(p.Callbacks) == 0
	resolved, err := resolveSlots(len(kinds), at, slot, func(i int, arg reflect.Type) error {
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
		if mode == Callback && input {
			return p.fillFields(i, arg, slot)
		}
		return nil
	})
	if err != nil {
		return err
	}
	copy(kinds, resolved)
	return nil
}

func (p *Layout[K]) fillFields(index int, t reflect.Type, slot func(reflect.Type) (K, bool)) error {
	if t.Kind() != reflect.Struct {
		return nil
	}
	if p.Fields == nil {
		p.Fields = make(map[int][]K)
	}
	fields, err := resolveSlots(t.NumField(), func(i int) reflect.Type { return t.Field(i).Type }, slot, nil)
	if err != nil {
		return err
	}
	p.Fields[index] = fields
	return nil
}

func resolveSlots[K any](n int, at func(int) reflect.Type, slot func(reflect.Type) (K, bool), validate func(int, reflect.Type) error) ([]K, error) {
	kinds := make([]K, n)
	for i := range kinds {
		typ := at(i)
		if validate != nil {
			if err := validate(i, typ); err != nil {
				return nil, err
			}
		}
		var ok bool
		kinds[i], ok = slot(typ)
		if !ok {
			return nil, unsupportedHostType(typ)
		}
	}
	return kinds, nil
}

func isHostFunction(t reflect.Type) bool {
	return t.Kind() == reflect.Func && t.PkgPath() == ""
}

func unsupportedHostType(t reflect.Type) error {
	return fmt.Errorf("unsupported host type %v", t)
}
