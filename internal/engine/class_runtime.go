package engine

import (
	"fmt"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ClassModel supplies native ownership only. The VM binds script methods,
// copies records, resolves live field addresses and publishes group slices.
// ClassModel is deliberately stateless so one generated model can be shared
// by all programs and instances.
type ClassModel struct {
	New      func(names ...string) any
	Lookup   func(root any, name string) any
	Register func(native any, instance host.ClassInstance)
	Group    func(root any, field, class string, publish func(int, func(int) any))
}

// ClassRuntime owns the VM side of a linked class plan for one instance.
// Native callbacks stay in ClassModel. Every operation here validates script
// object ownership and uses the instance's live field storage.
type ClassRuntime struct {
	instance *Instance
}

// ClassRuntime returns the executable class operations for this instance.
// The zero value is returned for ordinary programs and source-only lifecycles.
func (i *Instance) ClassRuntime() ClassRuntime {
	if i == nil || i.program == nil || len(i.program.classes) == 0 {
		return ClassRuntime{}
	}
	return ClassRuntime{instance: i}
}

// Prepare address and copy operations once per program. A named value
// can need either operation or both. Only live addresses are per object.
type classLayout struct {
	*bytecode.Class
	live, copies []*bytecode.ClassField
	index        map[string]int
}

func linkClasses(plan *bytecode.ClassPlan) []classLayout {
	if plan == nil || plan.Root.TypeID == 0 {
		return nil
	}
	layouts := make([]classLayout, 0, len(plan.Works)+1)
	for c := range plan.All() {
		layout := classLayout{Class: c, live: make([]*bytecode.ClassField, 0, len(c.Fields))}
		for j := range c.Fields {
			f := &c.Fields[j]
			if f.Copy != 0 {
				layout.copies = append(layout.copies, f)
				if f.Address == 0 {
					continue
				}
			}
			layout.live = append(layout.live, f)
		}
		if len(layout.live) >= 8 {
			layout.index = make(map[string]int, len(layout.live))
			for j, f := range layout.live {
				layout.index[f.Name] = j
			}
		}
		layouts = append(layouts, layout)
	}
	return layouts
}

// ValidateClasses checks every callable reference before an image is run.
// A source-defined lifecycle has descriptors but no linked methods.
func (code *Code) ValidateClasses() error {
	valid := func(id int, result Kind, params ...Kind) bool {
		if id <= 0 || id > len(code.Funcs) {
			return false
		}
		f := code.Funcs[id-1]
		if f == nil || f.Variadic || len(f.Captures) != 0 || !slices.Equal(f.Params, params) {
			return false
		}
		if result == Void {
			return len(f.Results) == 0
		}
		return len(f.Results) == 1 && f.Results[0] == result
	}
	for c := range code.Classes.All() {
		if c.TypeID == 0 {
			continue
		}
		attach := []Kind{PointerKind, AnyKind}
		if c.CanClone {
			attach = append(attach, Boolean)
		}
		if !valid(c.Attach, Void, attach...) || !c.MethodOnly && !valid(c.Entry, Void, PointerKind) {
			return fmt.Errorf("ixgo2: invalid lifecycle methods for class %q", c.Name)
		}
		for _, f := range c.Fields {
			if f.Address != 0 && !valid(f.Address, AnyKind, PointerKind) || f.Copy != 0 && !valid(f.Copy, Void, PointerKind) {
				return fmt.Errorf("ixgo2: invalid field methods for %s.%s", c.Name, f.Name)
			}
		}
	}
	return nil
}

// Mount is the VM-native class operation. XGo has already assigned its
// work pointers. Validate their types and owners before allowing the native
// factory to observe any part of the project.
func (r ClassRuntime) Mount(m ClassModel, rootValue any, workValues []any) {
	i := r.instance
	if i == nil {
		panic("ixgo2: class runtime requires a linked instance")
	}
	plan, layouts := i.program.code.Classes, i.program.classes
	if len(layouts) != len(workValues)+1 {
		panic("ixgo2: class mount does not match the linked project")
	}
	if m.New == nil || m.Register == nil || len(workValues) != 0 && m.Lookup == nil || len(plan.Groups) != 0 && m.Group == nil {
		panic("ixgo2: incomplete class mount")
	}
	root := i.classReceiver(&plan.Root, rootValue)
	// The caller may reuse workValues as soon as a native hook runs.
	works := make([]*scriptBox, len(workValues))
	names := make([]string, len(workValues))
	for j, value := range workValues {
		names[j] = plan.Works[j].Name
		works[j] = i.classReceiver(&plan.Works[j], value)
	}
	native := m.New(names...)
	register := classRegistrar(m.Register)
	register.attach(&layouts[0], root, native, false)
	for _, g := range plan.Groups {
		class := &layouts[g.Work+1]
		m.Group(native, g.Field, class.Name, register.publisher(root, g.Index, works[g.Work], class))
	}
	for j, work := range works {
		class := &layouts[j+1]
		register.attach(class, work, m.Lookup(native, class.Name), false)
	}
}

// Mount is the host-call adapter for the framework entry. The VM operation
// itself lives on ClassRuntime so other generated or native hosts can invoke
// the same checked primitive without duplicating register decoding.
func (m ClassModel) Mount(f CallFrame) {
	i := f.Instance()
	if i == nil {
		panic("ixgo2: class mount requires an active instance")
	}
	i.ClassRuntime().Mount(m, f.Any(0), HostSlice[any](f, 1))
}

// Descendants only retain the attachment operation, independently
// of the factory, prototype lookup and group registry.
type classRegistrar func(any, host.ClassInstance)

// Snapshot before attachment or Main so new groups keep the original owner
// link without inheriting changes made later to the live prototype.
func (register classRegistrar) publisher(root *scriptBox, index int, work *scriptBox, class *classLayout) func(int, func(int) any) {
	template := work.classFields().Clone()
	return func(n int, at func(int) any) {
		if n < 0 || n > MaxElements || n > 0 && at == nil {
			panic("ixgo2: invalid class group")
		}
		items := make([]Slot, n)
		for k := range items {
			item := work.withFields(template)
			register.attach(class, item, at(k), false)
			items[k] = item.value
		}
		storage.Store(&root.classFields()[index], Slot{X: items})
	}
}

func (i *Instance) classReceiver(class *bytecode.Class, x any) *scriptBox {
	b := i.checkedBox(x)
	if !b.initialized() || b.typ.Kind != PointerKind || b.typ.ID != class.TypeID || len(b.classFields()) != class.Width {
		panic("ixgo2: invalid script receiver for " + class.Name)
	}
	return b
}

func (b *scriptBox) classFields() Fields {
	cell := stableCell(b.value)
	if cell == nil {
		return nil
	}
	fields, _ := cell.X.(Fields)
	return fields
}

func (b *scriptBox) withFields(src Fields) *scriptBox {
	return &scriptBox{owner: b.owner, typ: b.typ, value: Slot{X: &Slot{X: src.Clone()}}}
}

func (b *scriptBox) classCall(id int, args ...Slot) Value {
	// ValidateClasses guarantees that lifecycle methods have no captures.
	return b.owner.runCallback(b.owner.program.code.Funcs[id-1], nil, args)
}

type classInstance struct {
	register classRegistrar
	layout   *classLayout
	box      *scriptBox
	fields   []any
}

func (register classRegistrar) attach(class *classLayout, b *scriptBox, native any, cloned bool) {
	base := fieldAddress(b.value, class.BaseIndex)
	if class.CanClone {
		b.classCall(class.Attach, base, Slot{X: native}, vm.Boolean(cloned))
	} else {
		b.classCall(class.Attach, base, Slot{X: native})
	}
	// Address methods can install observers. Run each exactly once, before
	// exposing the instance to native code, even for fields never looked up.
	o := &classInstance{register: register, layout: class, box: b, fields: make([]any, len(class.live))}
	for j, field := range class.live {
		o.fields[j] = b.classPointer(field)
	}
	register(native, o)
}

func (o *classInstance) ScriptObject() any { return o.box }

func (o *classInstance) Run() {
	if entry := o.layout.Entry; entry != 0 {
		o.box.classCall(entry, o.box.value)
	}
}

func (o *classInstance) Fork(child any) bool {
	if !o.layout.CanClone {
		return false
	}
	next := o.box.withFields(o.box.classFields())
	for _, field := range o.layout.copies {
		next.classCall(field.Copy, fieldAddress(next.value, field.Index))
	}
	o.register.attach(o.layout, next, child, true)
	return true
}

func (o *classInstance) FieldPtr(name string) any {
	if index := o.layout.index; index != nil {
		if j, ok := index[name]; ok {
			return o.fields[j]
		}
	} else {
		for j := len(o.fields) - 1; j >= 0; j-- {
			if o.layout.live[j].Name == name {
				return o.fields[j]
			}
		}
	}
	return nil
}

func (b *scriptBox) classPointer(field *bytecode.ClassField) any {
	if field.Address != 0 {
		v := b.classCall(field.Address, fieldAddress(b.value, field.Index))
		return host.FieldPointer(v.plainSlot().X)
	}
	cell := &b.classFields()[field.Index]
	switch field.Type {
	case "int":
		return scalarAddress(cell, Integer)
	case "bool":
		return scalarAddress(cell, Boolean)
	case "string":
		return scalarAddress(cell, Text)
	case "float64":
		return scalarAddress(cell, Floating)
	case "any":
		return &shareAnyField(cell, nil).value.X
	}
	panic("ixgo2: invalid scalar class field " + field.Name)
}
