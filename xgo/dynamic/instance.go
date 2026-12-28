// Package dynamic connects native XGo projects and work classes to their
// script instances. It does not depend on a particular VM.
package dynamic

import "github.com/joeykchen/ixgo2/internal/host"

// Instance is the live script object attached to native storage.
type Instance = host.ClassInstance

// callbacks adapts a custom lifecycle. VM mounts supply Instance directly.
type callbacks struct {
	self   any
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
func NewInstance(self any, main func(), clone func(any), pairs ...any) Instance {
	if len(pairs)%2 != 0 {
		panic("dynamic: expected field names and addresses in pairs")
	}
	inst := &callbacks{self: self, main: main, clone: clone}
	if len(pairs) == 0 {
		return inst
	}
	// Small instances are common in groups. Avoid a map for these, but
	// bound the cost of lookup in larger classes.
	if n := len(pairs) / 2; n < 8 {
		inst.fields = make([]field, n)
		for i := range inst.fields {
			inst.fields[i] = field{pairs[2*i].(string), host.FieldPointer(pairs[2*i+1])}
		}
	} else {
		inst.index = make(map[string]any, n)
		for len(pairs) != 0 {
			inst.index[pairs[0].(string)] = host.FieldPointer(pairs[1])
			pairs = pairs[2:]
		}
	}
	return inst
}

func (c *callbacks) ScriptObject() any { return c.self }

func (c *callbacks) Run() {
	if c.main != nil {
		c.main()
	}
}

func (c *callbacks) Fork(target any) bool {
	if c.clone == nil {
		return false
	}
	c.clone(target)
	return true
}

func (c *callbacks) FieldPtr(name string) any {
	if c.index != nil {
		return c.index[name]
	}
	for i := len(c.fields) - 1; i >= 0; i-- {
		if f := &c.fields[i]; f.name == name {
			return f.ptr
		}
	}
	return nil
}

// Self returns the script object of an attached native class.
func Self(inst Instance) any {
	if inst == nil {
		return nil
	}
	return inst.ScriptObject()
}

// Run enters an attached class. A native object may exist before mounting.
func Run(inst Instance) {
	if inst != nil {
		inst.Run()
	}
}

// FieldPtr returns a live address, or nil before attachment.
func FieldPtr(inst Instance, name string) any {
	if inst == nil {
		return nil
	}
	return inst.FieldPtr(name)
}
