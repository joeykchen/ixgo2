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
// The zero value is returned for ordinary programs.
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
	live   []*bytecode.ClassField
	copies []classCopy
	index  map[string]int
}

type classCopy struct {
	*bytecode.ClassField
	zero any
}

// A record template has nil slots for all scalars and references.
// Only inline arrays have non-nil storage at the leaves.
func containsArray(zero Slot) bool {
	if fields, ok := zero.X.(Fields); ok {
		return slices.ContainsFunc(fields, containsArray)
	}
	return zero.X != nil
}

// AddGroupZero retains only managed fields that need an array template.
// The rest of the class may have large arrays unrelated to copying.
func (code *Code) AddGroupZero(work, rule int, zero Slot) {
	if !containsArray(zero) {
		return
	}
	if code.groupZeros == nil {
		code.groupZeros = make([]Fields, len(code.Classes.Works))
	}
	if code.groupZeros[work] == nil {
		code.groupZeros[work] = make(Fields, len(code.Classes.Works[work].Fields))
	}
	code.groupZeros[work][rule] = zero
}

func linkClasses(plan *bytecode.ClassPlan, zeros []Fields) []classLayout {
	if plan == nil {
		return nil
	}
	layouts := make([]classLayout, 0, len(plan.Works)+1)
	for c := range plan.All() {
		layout := classLayout{Class: c, live: make([]*bytecode.ClassField, 0, len(c.Fields))}
		var zero Fields
		if work := len(layouts) - 1; work >= 0 && len(zeros) != 0 {
			zero = zeros[work]
		}
		for j := range c.Fields {
			f := &c.Fields[j]
			if f.Copy != 0 {
				rule := classCopy{ClassField: f}
				if zero != nil {
					rule.zero = zero[j].X
				}
				layout.copies = append(layout.copies, rule)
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
			return fmt.Errorf("ixgo2: unlinked class %q", c.Name)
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
	if i.stoppingHost() {
		return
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

// BindClasses adapts the framework entry to the VM callback scheduler. The
// linked lifecycle methods share the caller's frames, budget and cancellation.
func BindClasses(m ClassModel) HostSpec {
	return HostSpec{
		GoFunc:  (func(any, ...any))(nil),
		reenter: true,
		Invoke: func(f CallFrame) {
			f.Instance().ClassRuntime().Mount(m, f.Any(0), HostSlice[any](f, 1))
		},
	}
}

// Descendants only retain the attachment operation, independently
// of the factory, prototype lookup and group registry.
type classRegistrar func(any, host.ClassInstance)

// Snapshot before attachment or Main so new groups keep the original owner
// link without inheriting changes made later to the live prototype.
func (register classRegistrar) publisher(root *scriptBox, index int, work *scriptBox, class *classLayout) func(int, func(int) any) {
	template := work.copyClass(class, false)
	return func(n int, at func(int) any) {
		if root.owner.stoppingHost() {
			return
		}
		if n < 0 || n > MaxElements || n > 0 && at == nil {
			panic("ixgo2: invalid class group")
		}
		items := make([]Slot, n)
		for k := range items {
			item := template.copyClass(class, false)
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

// A group starts from the pre-attachment template. Its zero fields may not
// yet have backing storage (an address method can allocate it on attach).
// Detach references both on capture and on each publication. A fork always
// runs the copy hooks of its already attached parent.
func (b *scriptBox) copyClass(class *classLayout, fork bool) *scriptBox {
	fields := b.classFields().Clone()
	next := &scriptBox{owner: b.owner, typ: b.typ, value: Slot{X: &Slot{X: fields}}}
	for _, field := range class.copies {
		if fork || initializedClassField(fields[field.Index], field.zero) {
			next.classCall(field.Copy, fieldAddress(next.value, field.Index))
		}
	}
	return next
}

// An array has backing storage even at its zero value. Only the
// compiler's template can distinguish it from an allocated slice.
func initializedClassField(v Slot, zero any) bool {
	if fields, ok := v.X.(Fields); ok {
		z, _ := zero.(Fields)
		return initializedFields(fields, z)
	}
	if zero != nil {
		if a, ok := zero.([]Slot); ok {
			return initializedFields(v.X.([]Slot), a)
		}
		return !equalArrays(v.X, zero)
	}
	switch v.Kind() {
	case vm.BoolKind:
		return v.Bool()
	case vm.FloatKind:
		return v.Float() != 0
	case vm.ComplexKind:
		return v.Complex() != 0
	case vm.TextKind:
		return v.Text() != ""
	}
	return v.X != nil || v.I != 0
}

func initializedFields(fields, zero Fields) bool {
	for j, v := range fields {
		var z any
		if zero != nil {
			z = zero[j].X
		}
		if initializedClassField(v, z) {
			return true
		}
	}
	return false
}

func (b *scriptBox) classCall(id int, args ...Slot) Value {
	// ValidateClasses guarantees that lifecycle methods have no captures.
	fn := b.owner.program.code.Funcs[id-1]
	if s := b.owner.hostSession; s != nil && s.phase == callbackActive {
		out := s.request(&Closure{Fn: fn}, args)
		if len(out) == 0 {
			return Value{}
		}
		return Value{out[0], AnyKind}
	}
	return b.owner.runCallback(fn, nil, args)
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
	if entry := o.layout.Entry; entry != 0 && !o.box.owner.stoppingHost() {
		o.box.classCall(entry, o.box.value)
	}
}

func (o *classInstance) Fork(child any) bool {
	if !o.layout.CanClone || o.box.owner.stoppingHost() {
		return false
	}
	next := o.box.copyClass(o.layout, true)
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
	if field.Type == "any" {
		return anyFieldAddress(cell)
	}
	if k, ok := classScalar[field.Type]; ok {
		return scalarAddress(cell, k)
	}
	panic("ixgo2: invalid scalar class field " + field.Name)
}

// The plan uses canonical Go names, including int32 for rune and uint8 for byte.
var classScalar = map[string]Kind{
	"bool": Boolean, "string": Text, "float32": Float32Kind, "float64": Floating,
	"int": Integer, "int8": Int8Kind, "int16": Int16Kind, "int32": RuneKind, "int64": Int64Kind,
	"uint": UintKind, "uint8": ByteKind, "uint16": Uint16Kind, "uint32": Uint32Kind,
	"uint64": Uint64Kind, "uintptr": UintptrKind,
}
