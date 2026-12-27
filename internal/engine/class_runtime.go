package engine

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

// ClassModel supplies host-owned operations for an immutable ClassPlan.
// Callbacks receive detached descriptors and may retain their host values.
type ClassModel struct {
	// New constructs a work class or a root when NewRoot is not supplied.
	New func(bytecode.Class) any
	// NewRoot constructs the project root and receives the declared work names.
	// It lets a generated host construct the project through the VM lifecycle
	// without exposing a framework-specific factory to the caller.
	NewRoot func(class bytecode.Class, works []string) any
	Attach  func(class bytecode.Class, script any, native any, cloned bool)
	Clone   func(class bytecode.Class, target any, source any)
	Group   func(bytecode.ClassGroup, []any)
	Field   func(owner any, name string) any
}

// ClassRuntime turns a persisted class plan into checked host operations.
// It owns no VM state and can therefore be shared by setup code for one
// instance while the immutable plan remains safe to reuse across programs.
type ClassRuntime struct {
	plan     *bytecode.ClassPlan
	bindings ClassModel
}

func (i *Instance) InstallClasses(model ClassModel) (*ClassRuntime, error) {
	if i == nil || i.program == nil {
		return nil, fmt.Errorf("ixgo2: class runtime requires an instance")
	}
	// SetClasses and image linking own their snapshots. A later SetClasses
	// replaces the pointer. Plan and FindClass detach all outgoing fields.
	plan := i.program.code.Classes
	if plan == nil {
		return nil, fmt.Errorf("ixgo2: instance has no class plan")
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	runtime := &ClassRuntime{plan: plan, bindings: model}
	i.classRuntime = runtime
	return runtime, nil
}

// InstallClassModel installs a host model. The model can provide only the
// callbacks used by the loaded class plan.
func (i *Instance) InstallClassModel(model ClassModel) (*ClassRuntime, error) {
	return i.InstallClasses(model)
}

// InstallClassFactory creates and installs one model for this instance. A
// factory is useful for generated hosts whose callbacks retain per-project
// state such as the native root object.
func (i *Instance) InstallClassFactory(factory func() ClassModel) (*ClassRuntime, error) {
	if factory == nil {
		return nil, fmt.Errorf("ixgo2: class runtime requires a model factory")
	}
	return i.InstallClasses(factory())
}

// ClassesRuntime returns the class operations installed on this instance.
func (i *Instance) ClassesRuntime() *ClassRuntime {
	if i == nil {
		return nil
	}
	return i.classRuntime
}

// Plan returns a detached copy of the metadata used by this runtime.
func (r *ClassRuntime) Plan() *bytecode.ClassPlan {
	if r == nil {
		return nil
	}
	return r.plan.Clone()
}

func (r *ClassRuntime) class(name string) (bytecode.Class, error) {
	if r == nil || r.plan == nil {
		return bytecode.Class{}, fmt.Errorf("ixgo2: class runtime is nil")
	}
	class, ok := r.plan.FindClass(name)
	if !ok {
		return bytecode.Class{}, fmt.Errorf("ixgo2: unknown class %q", name)
	}
	return class, nil
}

// New constructs a host object for a declared class.
func (r *ClassRuntime) New(name string) (any, error) {
	class, err := r.class(name)
	if err != nil {
		return nil, err
	}
	if r.bindings.New == nil {
		return nil, fmt.Errorf("ixgo2: class runtime has no constructor")
	}
	return r.bindings.New(class), nil
}

// NewRoot constructs the project root and passes the requested work names to
// a generated lifecycle model. The names are copied before crossing the host
// boundary so a variadic argument buffer cannot be retained.
func (r *ClassRuntime) NewRoot(works ...string) (any, error) {
	class, err := r.classRoot()
	if err != nil {
		return nil, err
	}
	if r.bindings.NewRoot != nil {
		return r.bindings.NewRoot(class, append([]string(nil), works...)), nil
	}
	return r.New(class.Name)
}

func (r *ClassRuntime) classRoot() (bytecode.Class, error) {
	if r == nil || r.plan == nil {
		return bytecode.Class{}, fmt.Errorf("ixgo2: class runtime is nil")
	}
	class, ok := r.plan.FindClass(r.plan.Root.Name)
	if !ok {
		return bytecode.Class{}, fmt.Errorf("ixgo2: class plan has no root")
	}
	return class, nil
}

// Attach connects a script object and its host handle.
func (r *ClassRuntime) Attach(name string, script, native any, cloned bool) error {
	class, err := r.class(name)
	if err != nil {
		return err
	}
	if r.bindings.Attach == nil {
		return fmt.Errorf("ixgo2: class runtime has no attach operation")
	}
	r.bindings.Attach(class, script, native, cloned)
	return nil
}

// Clone attaches target as a clone of source when the plan permits cloning.
func (r *ClassRuntime) Clone(name string, target, source any) error {
	class, err := r.class(name)
	if err != nil {
		return err
	}
	if !class.CanClone {
		return fmt.Errorf("ixgo2: class %q cannot be cloned", name)
	}
	if r.bindings.Clone == nil {
		return fmt.Errorf("ixgo2: class runtime has no clone operation")
	}
	r.bindings.Clone(class, target, source)
	return nil
}

// ReplaceGroup publishes a fresh ordered group. InstallClasses has already
// checked the group and its class against the same immutable snapshot.
func (r *ClassRuntime) ReplaceGroup(field string, values []any) error {
	if r == nil || r.plan == nil {
		return fmt.Errorf("ixgo2: class runtime is nil")
	}
	group, ok := r.plan.FindGroup(field)
	if !ok {
		return fmt.Errorf("ixgo2: unknown class group %q", field)
	}
	if r.bindings.Group == nil {
		return fmt.Errorf("ixgo2: class runtime has no group operation")
	}
	items := append([]any(nil), values...)
	r.bindings.Group(group, items)
	return nil
}

// Field resolves a live host field through the installed model.
func (r *ClassRuntime) Field(owner any, name string) (any, error) {
	if r == nil || r.plan == nil {
		return nil, fmt.Errorf("ixgo2: class runtime is nil")
	}
	if r.bindings.Field == nil {
		return nil, fmt.Errorf("ixgo2: class runtime has no field operation")
	}
	if name == "" {
		return nil, fmt.Errorf("ixgo2: empty class field")
	}
	return r.bindings.Field(owner, name), nil
}
