// Package dynamic connects native XGo projects and work classes to an
// interpreter through callbacks. It does not depend on a particular VM.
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

// Self returns the script object associated with a native handle's data.
func Self(data any) any {
	if inst, ok := data.(Instance); ok {
		return inst.ScriptObject()
	}
	return nil
}

// Run invokes the entry callback if the instance is attached.
func Run(data any) {
	if inst, ok := data.(Instance); ok {
		inst.Run()
	}
}

// Bind attaches a fresh instance from the immediate parent before running
// its entry. An original already has its instance.
func Bind[W any](target, source *W, data func(*W) any) {
	if source != nil {
		parent, ok := data(source).(Instance)
		if !ok || !parent.Fork(target) {
			return
		}
	}
	Run(data(target))
}

// FieldPtr resolves attached storage by default. The host can override the
// lookup for a work object or, with a nil target, the project.
func FieldPtr[W any](data any, lookup func(*W, string) (any, bool), target *W, name string) any {
	if lookup == nil {
		if inst, ok := data.(Instance); ok {
			return inst.FieldPtr(name)
		}
	} else if ptr, ok := lookup(target, name); ok {
		return host.FieldPointer(ptr)
	}
	return nil
}
