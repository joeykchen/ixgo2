package engine

import (
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/reflectx"
)

// go/types orders the exported method set by identifier. Share the regular
// method target, including any promotion, pointer adjustment or instantiation.
type ReflectedMethod struct {
	Name      string
	Wrapper   *Function
	Signature *DynamicType
	Path      string
	Abstract  Type
	Expr      *DynamicType
	Target    *Function
}

type methodList []ReflectedMethod

func (ms methodList) at(i int) *ReflectedMethod {
	if i < 0 || i >= len(ms) {
		panic("reflect: Method index out of range")
	}
	return &ms[i]
}
func (ms methodList) index(name string) int {
	return slices.IndexFunc(ms, func(m ReflectedMethod) bool { return m.Name == name })
}

func (i *Instance) typeMethods(t Slot) methodList {
	if d := i.program.code.Reflected[t.X.(Type)]; d != nil {
		return d.Listed
	}
	return nil
}

func (m ReflectedMethod) slot(i *Instance, index int) Slot {
	var fn Slot
	typ := m.Abstract
	if m.Target != nil {
		typ = m.Expr.View
		fn = reflected(i, m.Expr, Slot{X: &Closure{Fn: m.Target}}).slot()
	}
	return methodSlot(m.Name, m.Path, typ, fn, index)
}

func methodSlot(name, path string, typ Type, fn Slot, index int) Slot {
	return Slot{X: Fields{{Text: name}, {Text: path}, {X: typ}, fn, {I: index}}}
}

func (v valueView) methods() methodList {
	if v.box != nil {
		return v.box.typ.Listed
	}
	if v.native.NumMethod() != 0 {
		panic("reflect: native methods are not available")
	}
	return nil
}

func (v valueView) bindMethod(m *ReflectedMethod) Slot {
	x := v.box
	if x.typ.Kind.IsInterface() {
		data := v.data()
		if data.X == nil {
			panic("reflect: Method on nil interface value")
		}
		// An unexported method can be inspected on the interface, but
		// has no entry in the concrete receiver's exported method list.
		if m.Path != "" {
			return valueView{private: m, access: v.access}.slot()
		}
		impl := x.owner.valueOf(data.X)
		impl.access = v.access
		ms := impl.methods()
		return impl.bindMethod(ms.at(ms.index(m.Name)))
	}
	// A reflected method keeps an addressable receiver live. The wrapper
	// copies a value receiver at invocation, as for an ordinary method.
	return valueView{box: &scriptBox{x.owner, m.Signature, m.bound(v.cell())}, access: v.access}.slot()
}

func (m ReflectedMethod) bound(receiver *Slot) Slot {
	return Slot{X: &Closure{Fn: m.Wrapper, cells: []*Slot{receiver}}}
}

func (i *Instance) nativeTypeMethod(m reflect.Method) Slot {
	fn := valueView{native: m.Func, owner: i}
	return methodSlot(m.Name, m.PkgPath, m.Type, fn.slot(), m.Index)
}

func (q *querySet) bindMethodQueries() {
	q.method("NumMethod", reflect.Type.NumMethod, func(i *Instance, r []Slot) {
		if t, ok := r[0].X.(reflect.Type); ok {
			r[0] = Slot{I: t.NumMethod()}
			return
		}
		r[0] = Slot{I: len(i.typeMethods(r[0]))}
	})
	q.method("Method", reflect.Type.Method, func(i *Instance, r []Slot) {
		if t, ok := r[0].X.(reflect.Type); ok {
			r[0] = i.nativeTypeMethod(t.Method(r[1].I))
			return
		}
		methods := i.typeMethods(r[0])
		r[0] = methods.at(r[1].I).slot(i, r[1].I)
	})
	q.method("MethodByName", reflect.Type.MethodByName, func(i *Instance, r []Slot) {
		if t, ok := r[0].X.(reflect.Type); ok {
			m, found := t.MethodByName(r[1].Text)
			r[0], r[1] = i.nativeTypeMethod(m), Slot{B: found}
			return
		}
		methods := i.typeMethods(r[0])
		n := methods.index(r[1].Text)
		if n < 0 {
			r[0], r[1] = (ReflectedMethod{}).slot(i, 0), Slot{}
			return
		}
		r[0], r[1] = methods[n].slot(i, n), Slot{B: true}
	})

	q.method("NumMethod", reflect.Value.NumMethod, func(_ *Instance, r []Slot) { r[0] = Slot{I: len(valueAt(r[0]).methods())} })
	q.method("Method", reflect.Value.Method, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		r[0] = v.bindMethod(v.methods().at(r[1].I))
	})
	q.method("MethodByName", reflect.Value.MethodByName, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		methods, name := v.methods(), r[1].Text
		i := methods.index(name)
		r[0] = Slot{}
		if i >= 0 {
			r[0] = v.bindMethod(&methods[i])
		}
	})
}

func (v valueView) callTarget(i *Instance, slice bool) *Function {
	if slice {
		v.requireExportedMethod("CallSlice")
	} else {
		v.requireExportedMethod("Call")
	}
	// A later REPL input may be the first to require an invocation adapter.
	if v.box != nil && v.canInterface() && v.box.owner == i {
		if fn := v.box.currentType().Invoke; fn != nil {
			return fn
		}
	}
	panic("reflect: expected a script function in this instance")
}

// A reflected argument must already be assignable. Numeric conversion is
// never implicit and foreign closures must not enter this instance.
func (v valueView) argument(i *Instance, t *DynamicType) Slot {
	if !v.valid() || !v.canInterface() {
		panic("reflect: unexported or zero argument")
	}
	if x := v.box; x != nil {
		if x.owner != i {
			panic("reflect: argument belongs to another instance")
		}
		if x.typ.ID == t.ID {
			return t.copy(v.data())
		}
		if x.typ.Kind.IsInterface() {
			return interfaceArgument(x.typ, t, v.data().X)
		}
	} else if v.native.Kind() == reflect.Interface {
		if dst := t.hostInterface(); dst == nil || !v.native.Type().AssignableTo(dst) {
			panic("reflect: incompatible interface argument")
		}
		return Slot{X: v.native.Interface()}
	}
	x := v.unbox()
	if t.Kind == AnyKind {
		return Slot{X: x}
	}
	if data, ok := t.assert(i, x); ok {
		return data
	}
	// A defined composite and its unnamed counterpart may be assignable
	// despite having different assertion identities.
	if !t.Kind.IsInterface() && i.assignable(v.typ(), t.View) {
		return v.retype(t)
	}
	panic("reflect: cannot use " + v.typ().String() + " as type " + t.Name)
}

func (t *DynamicType) hostInterface() reflect.Type {
	if !t.Kind.IsInterface() {
		return nil
	}
	if t.NativeCheck != nil {
		return t.NativeCheck.GoType
	}
	return t.Kind.NativeType()
}

// Assignment uses the static interface method set, even for nil values.
func interfaceArgument(src, dst *DynamicType, value any) Slot {
	if !dst.Kind.IsInterface() || !reflectx.Implements(src.Methods, dst.Methods) {
		panic("reflect: incompatible interface argument")
	}
	return Slot{X: value}
}

type ReflectParams struct {
	Params   []*DynamicType
	Variadic *DynamicType
}

func (p ReflectParams) unpack(owner *Instance, dst, args []Slot, callSlice bool) {
	if callSlice && p.Variadic == nil {
		panic("reflect: CallSlice of non-variadic function")
	}
	pack := p.Variadic != nil && !callSlice
	n := len(p.Params)
	if pack {
		n--
	}
	if len(args) < n || (!pack && len(args) != n) {
		panic("reflect: wrong argument count")
	}
	unpackValues(owner, dst, args, p.Params[:n])
	if !pack {
		return
	}
	dst[n] = Slot{X: p.Params[n].packSequence(owner, p.Variadic, args[n:])}
}

func (t *DynamicType) packSequence(owner *Instance, elem *DynamicType, args []Slot) any {
	seq := t.Kind.Sequence()
	values := seq.array.zero(len(args))
	for i, s := range args {
		seq.assign(values, i, valueAt(s).argument(owner, elem))
	}
	return values
}

func unpackValues(i *Instance, dst, values []Slot, signature []*DynamicType) {
	for j, t := range signature {
		dst[j] = valueAt(values[j]).argument(i, t)
	}
}

func packValues(i *Instance, signature []*DynamicType, args []Slot) Slot {
	values := make([]Slot, len(signature))
	for j, t := range signature {
		values[j] = reflected(i, t, args[j]).slot()
	}
	return Slot{X: values}
}

type reflectedCallback struct {
	owner    *Instance
	function Slot
}

func (cb reflectedCallback) unpack(dst, values []Slot, out []*DynamicType) {
	if len(values) != len(out) {
		panic("reflect: wrong return count from function created by MakeFunc")
	}
	unpackValues(cb.owner, dst, values, out)
}

func (i *Instance) makeReflection(t Type, fn Slot) valueView {
	target := i.program.code.Reflected[t]
	if target == nil || target.Factory == nil {
		panic("reflect: MakeFunc of non-function type")
	}
	cell := &Slot{X: reflectedCallback{i, fn}}
	cl := &Closure{Fn: target.Factory, cells: []*Slot{cell}}
	return reflected(i, target, Slot{X: cl})
}

type reflectAction uint8

const (
	UnpackArgs reflectAction = iota + 1
	PackResults
	PackArgs
	UnpackResults
)

// Invocation and MakeFunc use inverse conversions around a normal VM call.
type ReflectStep struct {
	Owner      int // ID of the function type on the argument conversion step.
	Action     reflectAction
	Base, Cell Reg
	Types      []int
	Variadic   int
	Signature  ReflectParams `ixb:"-"`
}

func (s *ReflectStep) bind() func([]Slot) {
	b, c, p := s.Base, s.Cell, s.Signature
	switch s.Action {
	case UnpackArgs:
		return func(r []Slot) {
			v := valueAt(r[0])
			p.unpack(v.box.owner, r[b:], sliceOf[Slot](r[1].X), r[1].B)
			r[1] = v.data()
		}
	case PackResults:
		return func(r []Slot) {
			if len(p.Params) == 0 {
				r[0] = Slot{}
			} else {
				r[0] = packValues(valueAt(r[0]).box.owner, p.Params, r[b:])
			}
		}
	case PackArgs:
		return func(r []Slot) {
			cb := r[c].X.(*Slot).X.(reflectedCallback)
			r[b] = cb.function
			r[b+1] = packValues(cb.owner, p.Params, r)
		}
	case UnpackResults:
		return func(r []Slot) {
			cb := r[c].X.(*Slot).X.(reflectedCallback)
			cb.unpack(r[b:], sliceOf[Slot](r[c+2].X), p.Params)
		}
	}
	panic("invalid reflection action")
}

// A variadic tail has a declared element type and a storage class.
// References and reflect.Value arguments share the same slot slice.
func (tail *DynamicType) variadicSliceOf(elem *DynamicType) bool {
	if !tail.hasView() || !elem.hasView() || !tail.Kind.IsSlice() || tail.View != SliceViewOf(elem.View) {
		return false
	}
	switch tail.Kind {
	case ReferenceSlice:
		return elem.Kind == PointerKind || elem.Kind.IsMap() || elem.Kind.IsSlice() || elem.Kind.IsChannel() || elem.Kind == ReflectValueKind
	case ArraySlice:
		return elem.Kind.IsArray()
	case emptySlice, recordSlice:
		return elem.Kind == Structure && elem.Shape != nil && (len(elem.Shape.Zero) == 0) == (tail.Kind == emptySlice)
	}
	return tail.Kind.Sequence().Elem == elem.Kind
}

func (s *ReflectStep) valid(n int) bool {
	b, c, w := int(s.Base), int(s.Cell), len(s.Signature.Params)
	if w != len(s.Types) || (s.Action == PackArgs || s.Action == UnpackArgs) != (s.Owner > 0) {
		return false
	}
	if s.Variadic != 0 && s.Action != UnpackArgs {
		return false
	}
	switch s.Action {
	case UnpackArgs, PackResults:
		return c == 0 && b >= 2 && b+w <= n
	case PackArgs:
		return c == w && b == c+1 && b+1 < n
	case UnpackResults:
		return b == c+3 && b+w <= n
	}
	return false
}

func (s *ReflectStep) image() *ReflectStep {
	v := &ReflectStep{Owner: s.Owner, Action: s.Action, Base: s.Base, Cell: s.Cell}
	v.Types, v.Variadic = s.Signature.image()
	return v
}

func (p ReflectParams) image() (ids []int, variadic int) {
	if len(p.Params) != 0 {
		ids = make([]int, len(p.Params))
		for i, t := range p.Params {
			ids[i] = t.ID
		}
	}
	if p.Variadic != nil {
		variadic = p.Variadic.ID
	}
	return ids, variadic
}

func (p *ReflectParams) link(bound map[int]*DynamicType, ids []int, variadic int) bool {
	p.Params = make([]*DynamicType, len(ids))
	for i, id := range ids {
		p.Params[i] = bound[id]
		if !p.Params[i].hasView() {
			return false
		}
	}
	if variadic != 0 {
		p.Variadic = bound[variadic]
		n := len(p.Params)
		return n > 0 && p.Params[n-1].variadicSliceOf(p.Variadic)
	}
	return true
}
