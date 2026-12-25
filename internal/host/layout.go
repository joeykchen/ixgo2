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
	slots := func(input bool, kinds []K, at func(int) reflect.Type, nested *map[int]*Layout[K]) error {
		allowFuncs := input && mode != Callback || !input && mode != Static && len(p.Callbacks) == 0
		for i := range kinds {
			arg := at(i)
			if allowFuncs && arg.Kind() == reflect.Func && arg.PkgPath() == "" {
				child, err := LayoutFor(arg, Callback, slot)
				if err != nil {
					return err
				}
				if *nested == nil {
					*nested = make(map[int]*Layout[K])
				}
				(*nested)[i] = child
			} else if !mode.Accepts(arg, input) {
				return fmt.Errorf("unsupported host type %v", arg)
			}
			k, ok := slot(arg)
			if !ok {
				return fmt.Errorf("unsupported host type %v", arg)
			}
			kinds[i] = k
			if mode == Callback && input && arg.Kind() == reflect.Struct {
				if p.Fields == nil {
					p.Fields = make(map[int][]K)
				}
				fields := make([]K, arg.NumField())
				for j := range fields {
					fields[j], ok = slot(arg.Field(j).Type)
					if !ok {
						return fmt.Errorf("unsupported host type %v", arg.Field(j).Type)
					}
				}
				p.Fields[i] = fields
			}
		}
		return nil
	}
	if err := slots(true, p.In, fn.In, &p.Callbacks); err != nil {
		return nil, err
	}
	if err := slots(false, p.Out, fn.Out, &p.Functions); err != nil {
		return nil, err
	}
	p.Exchange = max(1, len(p.Out))
	for _, cb := range p.Callbacks {
		p.Exchange = max(p.Exchange, len(cb.Out))
	}
	return p, nil
}
