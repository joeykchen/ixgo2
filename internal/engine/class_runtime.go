package engine

import (
	"fmt"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ClassModel supplies native ownership only. The VM binds script methods,
// copies records, resolves live field addresses and publishes group slices.
type ClassModel struct {
	New      func(names ...string) any
	Lookup   func(root any, name string) any
	Register func(native, self any, main func(), fork func(any), fields ...any)
	Group    func(root any, field, class string, publish func(int, func(int) any))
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

// Mount is the direct binding of the framework entry. XGo has already
// assigned its work pointers. Validate their types and owners before allowing
// the native factory to observe any part of the project.
func (m ClassModel) Mount(f CallFrame) {
	i := f.Instance()
	if i == nil {
		panic("ixgo2: class mount requires an active instance")
	}
	plan := i.program.code.Classes
	works := HostSlice[any](f, 1)
	if plan == nil || plan.Root.TypeID == 0 || len(plan.Works) != len(works) {
		panic("ixgo2: class mount does not match the linked project")
	}
	if m.New == nil || m.Register == nil || len(works) != 0 && m.Lookup == nil || len(plan.Groups) != 0 && m.Group == nil {
		panic("ixgo2: incomplete class mount")
	}
	root := i.classReceiver(&plan.Root, f.Any(0))
	names := make([]string, len(works))
	for j := range works {
		names[j] = plan.Works[j].Name
		i.classReceiver(&plan.Works[j], works[j])
	}
	native := m.New(names...)
	m.attach(&plan.Root, root, native, false)
	for _, g := range plan.Groups {
		class := &plan.Works[g.Work]
		work := works[g.Work].(*scriptBox)
		m.Group(native, g.Field, class.Name, m.publisher(root, g.Index, work, class))
	}
	for j := range plan.Works {
		class := &plan.Works[j]
		m.attach(class, works[j].(*scriptBox), m.Lookup(native, class.Name), false)
	}
}

// Snapshot before attachment or Main so new groups keep the original owner
// link without inheriting changes made later to the live prototype.
func (m *ClassModel) publisher(root *scriptBox, index int, work *scriptBox, class *bytecode.Class) func(int, func(int) any) {
	template := work.classFields().Clone()
	return func(n int, at func(int) any) {
		if n < 0 || n > MaxElements || n > 0 && at == nil {
			panic("ixgo2: invalid class group")
		}
		items := make([]Slot, n)
		for k := range items {
			item := work.withFields(template)
			m.attach(class, item, at(k), false)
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

func (b *scriptBox) classCall(id int, args ...Slot) []Slot {
	return b.owner.callRetained(&Closure{Fn: b.owner.program.code.Funcs[id-1]}, args)
}

func (m *ClassModel) attach(class *bytecode.Class, b *scriptBox, native any, cloned bool) {
	base := fieldAddress(b.value, class.BaseIndex)
	if class.CanClone {
		b.classCall(class.Attach, base, Slot{X: native}, vm.Boolean(cloned))
	} else {
		b.classCall(class.Attach, base, Slot{X: native})
	}
	var main func()
	if class.Entry != 0 {
		main = func() { b.classCall(class.Entry, b.value) }
	}
	var fork func(any)
	if class.CanClone {
		fork = func(child any) {
			next := b.withFields(b.classFields())
			for _, field := range class.Fields {
				if field.Copy != 0 {
					next.classCall(field.Copy, fieldAddress(next.value, field.Index))
				}
			}
			m.attach(class, next, child, true)
		}
	}
	pairs := make([]any, 0, 2*len(class.Fields))
	for _, field := range class.Fields {
		pairs = append(pairs, field.Name, b.classPointer(field))
	}
	m.Register(native, b, main, fork, pairs...)
}

func (b *scriptBox) classPointer(field bytecode.ClassField) any {
	if field.Address != 0 {
		return b.classCall(field.Address, fieldAddress(b.value, field.Index))[0].X
	}
	cell := &b.classFields()[field.Index]
	switch field.Type {
	case "int":
		return scalarAddress(cell, (*int)(nil))
	case "bool":
		return scalarAddress(cell, (*bool)(nil))
	case "string":
		return scalarAddress(cell, (*string)(nil))
	case "float64":
		return scalarAddress(cell, (*float64)(nil))
	case "any":
		return &shareAnyField(cell, nil).value.X
	}
	panic("ixgo2: invalid scalar class field " + field.Name)
}
