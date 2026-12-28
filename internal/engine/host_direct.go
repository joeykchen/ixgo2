package engine

import (
	"fmt"
	"go/token"
	"maps"
	"reflect"
	"weak"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type DirectFunc func(FunctionCall) Value

func Record(fields ...Value) Value { return Value{Slot{X: fields}, Structure} }

type FunctionCall struct {
	f      *Func
	args   []Slot
	params []DirectParam
}

type DirectParam struct {
	Kind    Kind
	Fields  []Kind
	Pointer bool
}

func (c FunctionCall) Arg(i int) Value {
	k := c.params[i].Kind
	if k == Structure {
		panic("use Field to read a record")
	}
	return Value{c.args[i], k}
}
func (c FunctionCall) Nil(i int) bool {
	return c.params[i].Pointer && c.args[i].X == nil && c.args[i].I == 0
}
func (c FunctionCall) Field(i, j int) Value {
	p := c.params[i]
	k := p.Fields[j]
	if p.Pointer {
		return Value{c.f.readRef(c.args[i], Reg(j+1)), k}
	}
	return Value{storage.Read(c.args[i].X.(Fields)[j]), k}
}
func (c FunctionCall) SetField(i, j int, v Value) {
	p := c.params[i]
	if !p.Pointer {
		panic("cannot mutate a value argument")
	}
	v.check(p.Fields[j])
	c.f.writeRef(c.args[i], Reg(j+1), v.plainSlot())
}

// Direct bindings share their host boundary. A record can only cross it
// through individually checked fields, never as an untyped Value.
func ValidDirectKind(k Kind) bool {
	return (k.IsScalar() || k.IsSlice() || k.IsChannel()) && !k.ScriptOnly()
}

func storeDirectResult(regs []Slot, dst Reg, k Kind, v Value) {
	v.check(k)
	if k != Void {
		regs[dst] = v.plainSlot()
	}
}

type DirectInvoker interface{ call(*Func, []Slot, Reg, Reg) }

type functionLayout struct {
	Origin HostOrigin
	Params []DirectParam
	Result DirectParam
}

type BoundFunc struct {
	functionLayout
	Invoke DirectFunc
}

func (m *BoundFunc) call(f *Func, r []Slot, d, start Reg) {
	v := m.Invoke(FunctionCall{f, r[int(start) : int(start)+len(m.Params)], m.Params})
	if m.Result.Kind == Structure {
		r[d] = m.Result.makeRecord(v)
		return
	}
	storeDirectResult(r, d, m.Result.Kind, v)
}

func (p DirectParam) makeRecord(v Value) Slot {
	if p.Pointer && v.k == Void {
		return Slot{}
	}
	v.check(Structure)
	result, err := v.recordSlot(p.Fields)
	if err != nil {
		panic(err.Error())
	}
	if p.Pointer {
		return Slot{X: &result}
	}
	return result
}

// Only Record values may supply fields across the host boundary.
func (v Value) recordSlot(layout []Kind) (Slot, error) {
	fields, ok := v.slot.X.([]Value)
	if !ok || len(fields) != len(layout) {
		return Slot{}, fmt.Errorf("direct result has %d fields, want %d", len(fields), len(layout))
	}
	data := make(Fields, len(fields))
	for j, x := range fields {
		switch {
		case x.k == layout[j]:
			data[j] = x.plainSlot()
		case layout[j] == EmptyRecord && x.k == Structure:
			var err error
			if data[j], err = x.recordSlot(nil); err != nil {
				return Slot{}, err
			}
		default:
			return Slot{}, fmt.Errorf("ixgo2: got %s, expected %s", x.k, layout[j])
		}
	}
	return Slot{X: data}, nil
}

type DirectMethod func(MethodCall) Value

type MethodCall struct {
	method *BoundMethod
	f      *Func
	args   []Slot
}

func (c MethodCall) Arg(i int) Value { return Value{c.args[i+1], c.method.Params[i]} }
func (c MethodCall) Nil() bool       { return c.method.Pointer && c.args[0].X == nil && c.args[0].I == 0 }
func (c MethodCall) receiver() Slot {
	if c.method.Pointer {
		return c.f.readRef(c.args[0], 0)
	}
	return c.args[0]
}
func (c MethodCall) Receiver() Value {
	if c.method.Receiver == Structure {
		panic("use Field to read a record receiver")
	}
	return Value{c.receiver(), c.method.Receiver}
}

// Handle accesses the optional first field of a proxy receiver. Declare
// this field as an unexported any with the tag ixgo2:"handle". Only the
// host provides the object, so the zero value has no associated handle.
func (c MethodCall) Handle() any {
	c.method.checkHandle()
	return storage.Read(c.receiver().X.(Fields)[0]).X
}

// SetHandle changes the association for a pointer receiver. A Go value
// copy of the proxy retains its prior association.
func (c MethodCall) SetHandle(value any) {
	c.method.checkHandle()
	c.SetField(0, Any(value))
}

func (m *methodLayout) checkHandle() {
	if len(m.Fields) == 0 || m.Fields[0] != AnyKind {
		panic("ixgo2: receiver has no host handle")
	}
}

func (c MethodCall) Field(i int) Value {
	return Value{storage.Read(c.receiver().X.(Fields)[i]), c.method.Fields[i]}
}
func (c MethodCall) SetReceiver(v Value) {
	if !c.method.Pointer {
		panic("cannot mutate a value receiver")
	}
	v.check(c.method.Receiver)
	c.f.writeRef(c.args[0], 0, v.plainSlot())
}
func (c MethodCall) SetField(i int, v Value) {
	if !c.method.Pointer {
		panic("cannot mutate a value receiver")
	}
	v.check(c.method.Fields[i])
	c.f.writeRef(c.args[0], Reg(i+1), v.plainSlot())
}

// Only the selector and register layout cross the bytecode boundary.
// Host functions and receiver data remain local to the running program.
type methodLayout struct {
	Name             string
	Pointer          bool
	Receiver, Result Kind
	Fields, Params   []Kind
}

type BoundMethod struct {
	methodLayout
	Invoke DirectMethod
}

func (m *BoundMethod) call(f *Func, regs []Slot, dst, start Reg) {
	args := regs[int(start) : int(start)+len(m.Params)+1]
	v := m.Invoke(MethodCall{m, f, args})
	storeDirectResult(regs, dst, m.Result, v)
}

// The named function preserves its original Go signature for validation.
type StaticTable[T any] func() *T

func (fn StaticTable[T]) table() reflect.Value { return reflect.ValueOf(fn()) }

type TableFactory struct {
	Name   string
	Type   reflect.Type
	new    func() reflect.Value
	Fields []FactoryField
}

// Compilation and image linking must accept exactly the same factories.
// Only the ordinary build can invoke an unadapted function.
func BindTable(name string, value any) (*TableFactory, error) {
	fn := reflect.ValueOf(value)
	if !hostabi.IsStructFactory(value) || fn.IsNil() || fn.Type().Out(0).Name() != "" {
		return nil, fmt.Errorf("ixgo2: expected non-nil table factory %q", name)
	}
	t := &TableFactory{Name: name, Type: fn.Type().Out(0).Elem()}
	if f, ok := value.(interface{ table() reflect.Value }); ok {
		t.new = f.table
	} else if t.new = reflectedTable(fn); t.new == nil {
		return nil, fmt.Errorf("ixgo2: table factory %q requires BindTable with ixgo2_noreflect", name)
	}
	return t, nil
}

func (t *TableFactory) call(f *Func, r []Slot, d, _ Reg) {
	r[d] = f.state.Instance.functionTable(t.new(), t.Fields)
}

// The table must support a direct adapter both at compilation and reload.
func TableFieldType(t reflect.Type, name, path string) reflect.Type {
	t = hostabi.TableSignature(t, name, path)
	if t == nil || Adapt(reflect.Zero(t).Interface()).Call == nil {
		return nil
	}
	return t
}

// CaptureCallable wraps a non-nil function argument or result in place.
func (child *Function) CaptureCallable(pc, out, test Reg) [4]Instruction {
	child.Captures[0].Src = out
	return [4]Instruction{
		{Op: OpNilRef, D: test, A: out},
		{Op: vm.True, D: pc + 4, A: test},
		{Op: OpBox, D: out, A: out},
		{Op: OpClosure, D: out, A: child.ID},
	}
}

func (f *Function) TableBody(pos token.Pos) {
	cell := Reg(len(f.Params))
	f.Size = int(cell) + 1 + len(f.Results)
	f.Captures = []Capture{{Dst: cell}}
	f.Calls = []NativeCall{tableCall(cell)}
	f.CallPlans = []HostCallPlan{{HostCall: HostCall{Table: true, X: cell}}}
	f.Code = []Instruction{{Op: vm.Host, D: cell + 1}, {Op: OpReturn, D: cell + 1}}
	f.finishWrapper(pos)
}

// The capture holds the current instance's function. Do not close over
// a factory, the returned table or a particular execution's registers.
func tableCall(cell Reg) NativeCall {
	return NativeCall{X: cell, CheckResults: true, Invoke: func(r []Slot, d, cell, _ Reg) {
		r[cell].X.(*Slot).X.(adapter)(r, d, 0, 1)
	}}
}

type FactoryField struct {
	Type reflect.Type
	Fn   *Function
}

// A script owns its copy of a host table. Coalesce live aliases in this
// instance, even across different factories. Periodically drop dead entries.
type factoryCache struct {
	tables map[any]weak.Pointer[Slot]
	sweep  int
}

func (i *Instance) functionTable(v reflect.Value, fields []FactoryField) Slot {
	if v.IsNil() {
		return Slot{}
	}
	if i.factoryValues == nil {
		i.factoryValues = &factoryCache{tables: make(map[any]weak.Pointer[Slot])}
	}
	cache := i.factoryValues
	key := v.Interface()
	if p := cache.tables[key].Value(); p != nil {
		return Slot{X: p}
	}
	if len(cache.tables) >= cache.sweep {
		maps.DeleteFunc(cache.tables, func(_ any, ref weak.Pointer[Slot]) bool { return ref.Value() == nil })
		cache.sweep = max(64, 2*len(cache.tables))
	}
	rec := make(Fields, len(fields))
	for j, f := range fields {
		field := v.Elem().Field(j)
		if !field.IsNil() {
			h := Adapt(field.Convert(f.Type).Interface())
			rec[j].X = &Closure{Fn: f.Fn, cells: []any{&Slot{X: h.Call}}}
		}
	}
	p := &Slot{X: rec}
	cache.tables[key] = weak.Make(p)
	return Slot{X: p}
}
