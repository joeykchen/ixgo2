// Package dynamic connects native XGo projects and work classes to an
// interpreter through callbacks. It does not depend on a particular VM.
package dynamic

import "reflect"

// Instance holds one script object's identity, callbacks and live fields.
type Instance struct {
	Self   any
	main   func()
	clone  func(any)
	fields []field
	index  map[string]any
}

type field struct {
	name string
	ptr  any
}

// NewInstance copies alternating field names and addresses. For duplicate
// names the last address wins. Either callback can be nil.
func NewInstance(self any, main func(), clone func(any), pairs ...any) *Instance {
	if len(pairs)%2 != 0 {
		panic("dynamic: expected field names and addresses in pairs")
	}
	inst := &Instance{Self: self, main: main, clone: clone}
	if len(pairs) == 0 {
		return inst
	}
	// Small instances are common in groups. Avoid a map for these, but
	// bound the cost of lookup in larger classes.
	if n := len(pairs) / 2; n < 8 {
		inst.fields = make([]field, n)
		for i := range inst.fields {
			inst.fields[i] = field{pairs[2*i].(string), pairs[2*i+1]}
		}
	} else {
		inst.index = make(map[string]any, n)
		for len(pairs) != 0 {
			inst.index[pairs[0].(string)] = pairs[1]
			pairs = pairs[2:]
		}
	}
	return inst
}

// Self returns the script object associated with a native handle's data.
func Self(data any) any {
	if inst, _ := data.(*Instance); inst != nil {
		return inst.Self
	}
	return nil
}

// Run invokes the entry callback if the instance is attached.
func Run(data any) {
	if inst, _ := data.(*Instance); inst != nil && inst.main != nil {
		inst.main()
	}
}

// Bind initializes a work class. For a clone the immediate parent first
// attaches a fresh instance to the target, then that instance runs its entry.
func Bind[W any](target, source *W, data func(*W) any) {
	if source != nil {
		parent, _ := data(source).(*Instance)
		if parent == nil || parent.clone == nil {
			return
		}
		parent.clone(target)
	}
	Run(data(target))
}

// Lookup resolves a live field on an attached instance. It also supports
// lookups during loading, before the script has registered its fields.
func Lookup(data any, name string) (any, bool) {
	inst, _ := data.(*Instance)
	if inst == nil {
		return nil, false
	}
	if inst.index != nil {
		ptr, ok := inst.index[name]
		return ptr, ok
	}
	for i := len(inst.fields) - 1; i >= 0; i-- {
		if f := &inst.fields[i]; f.name == name {
			return f.ptr, true
		}
	}
	return nil, false
}

// FieldPtr returns a non-nil pointer from the host's field lookup or nil.
// A nil target selects a project field.
func FieldPtr[W any](lookup func(*W, string) (any, bool), target *W, name string) any {
	if lookup == nil {
		return nil
	}
	ptr, ok := lookup(target, name)
	if v := reflect.ValueOf(ptr); ok && v.Kind() == reflect.Pointer && !v.IsNil() {
		return ptr
	}
	return nil
}
