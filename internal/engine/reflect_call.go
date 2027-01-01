package engine

import (
	"go/token"
	"reflect"
	"sort"
	"strings"

	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ReflectedMethod shares the regular method target, including any
// promotion, pointer adjustment or instantiation.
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

// Reflection lists exported methods first, then private methods.
// Each group is ordered by name.
func (m *ReflectedMethod) before(name string, exported bool) bool {
	if isExported := m.Path == ""; isExported != exported {
		return isExported
	}
	return m.Name < name
}

// CompareReflectedMethods breaks ties by package path. Name lookups
// ignore that last key and select the first matching private method.
func CompareReflectedMethods(a, b ReflectedMethod) int {
	if a.Name == b.Name {
		return strings.Compare(a.Path, b.Path)
	}
	if a.before(b.Name, b.Path == "") {
		return -1
	}
	return 1
}

func (ms methodList) index(name string) int {
	exported := token.IsExported(name)
	i := sort.Search(len(ms), func(i int) bool { return !ms[i].before(name, exported) })
	if i < len(ms) && ms[i].Name == name {
		return i
	}
	return -1
}

func (ms methodList) find(name string) (*ReflectedMethod, int) {
	i := ms.index(name)
	if i < 0 {
		return nil, -1
	}
	return &ms[i], i
}

func (ms methodList) slot(i *Instance, index int) Slot {
	return ms.at(index).slot(i, index)
}

func (ms methodList) namedSlot(i *Instance, name string) (Slot, bool) {
	m, index := ms.find(name)
	if m == nil {
		return Slot{}, false
	}
	return m.slot(i, index), true
}

func (t *DynamicType) listedMethods() methodList {
	if t == nil || t.ReflectInfo == nil {
		return nil
	}
	return t.Listed
}

func (i *Instance) typeMethods(t Slot) methodList {
	return i.program.code.Reflected[t.X.(Type)].listedMethods()
}

type methodSet struct {
	native reflect.Type
	script methodList
}

func (i *Instance) typeMethodSet(t Slot) methodSet {
	if typ, ok := t.X.(reflect.Type); nativeMethods && ok {
		return methodSet{native: typ}
	}
	return methodSet{script: i.typeMethods(t)}
}

func (ms methodSet) count() int {
	if ms.native != nil {
		return nativeMethodCount(ms.native)
	}
	return len(ms.script)
}

func (ms methodSet) at(i *Instance, index int) Slot {
	if ms.native != nil {
		return i.nativeTypeMethod(nativeMethodAt(ms.native, index))
	}
	return ms.script.slot(i, index)
}

func (ms methodSet) byName(i *Instance, name string) (Slot, bool) {
	if ms.native != nil {
		m, ok := nativeMethodByName(ms.native, name)
		if !ok {
			return Slot{}, false
		}
		return i.nativeTypeMethod(m), true
	}
	return ms.script.namedSlot(i, name)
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
	return Slot{X: Fields{vm.Str(name), vm.Str(path), {X: typ}, fn, {I: index}}}
}

func (v valueView) methods() methodList {
	if v.box != nil {
		return v.box.typ.listedMethods()
	}
	if nativeMethods && v.native.NumMethod() != 0 {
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
		impl := x.owner.valueOf(data.X).withAccess(v.access)
		ms := impl.methods()
		index := ms.index(m.Name)
		return impl.bindMethod(ms.at(index))
	}
	// A reflected method keeps an addressable receiver live. The wrapper
	// copies a value receiver at invocation, as for an ordinary method.
	return valueView{box: &scriptBox{x.owner, m.Signature, m.bound(v.cell())}, access: v.access}.slot()
}

func (v valueView) bindMethodAt(index int) Slot {
	return v.bindMethod(v.methods().at(index))
}

func (v valueView) bindMethodByName(name string) Slot {
	m, _ := v.methods().find(name)
	if m == nil {
		return Slot{}
	}
	return v.bindMethod(m)
}

func (m ReflectedMethod) bound(receiver *Slot) Slot {
	return Slot{X: &Closure{Fn: m.Wrapper, cells: []any{receiver}}}
}

// The registry needs the signature only. Passing the actual Method and
// MethodByName functions here would keep native method discovery reachable.
func (q *querySet) bindMethodQueries() {
	q.method("NumMethod", reflect.TypeOf(reflect.Type.NumMethod), func(i *Instance, r []Slot) {
		r[0] = Slot{I: i.typeMethodSet(r[0]).count()}
	})
	q.method("Method", reflect.TypeFor[func(reflect.Type, int) reflect.Method](), func(i *Instance, r []Slot) {
		r[0] = i.typeMethodSet(r[0]).at(i, r[1].I)
	})
	q.method("MethodByName", reflect.TypeFor[func(reflect.Type, string) (reflect.Method, bool)](), func(i *Instance, r []Slot) {
		method, found := i.typeMethodSet(r[0]).byName(i, r[1].Text())
		if !found {
			method = (ReflectedMethod{}).slot(i, 0)
		}
		r[0], r[1] = method, vm.Boolean(found)
	})

	q.method("NumMethod", reflect.TypeOf(reflect.Value.NumMethod), func(_ *Instance, r []Slot) { r[0] = Slot{I: len(valueAt(r[0]).methods())} })
	q.method("Method", reflect.TypeFor[func(reflect.Value, int) reflect.Value](), func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		r[0] = v.bindMethodAt(r[1].I)
	})
	q.method("MethodByName", reflect.TypeFor[func(reflect.Value, string) reflect.Value](), func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		r[0] = v.bindMethodByName(r[1].Text())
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
		if sig := v.box.currentType().Signature; sig != nil && sig.invoke != nil {
			return sig.invoke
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

func (s *ReflectSignature) unpack(owner *Instance, dst, args []Slot, callSlice bool) {
	if callSlice && s.Variadic == nil {
		panic("reflect: CallSlice of non-variadic function")
	}
	pack := s.Variadic != nil && !callSlice
	n := len(s.In)
	if pack {
		n--
	}
	if len(args) < n || (!pack && len(args) != n) {
		panic("reflect: wrong argument count")
	}
	unpackValues(owner, dst, args, s.In[:n])
	if pack {
		dst[n] = Slot{X: s.In[n].packSequence(owner, s.Variadic, args[n:])}
	}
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
	if target == nil || target.Signature == nil || target.Signature.factory == nil {
		panic("reflect: MakeFunc of non-function type")
	}
	cell := &Slot{X: reflectedCallback{i, fn}}
	cl := &Closure{Fn: target.Signature.factory, cells: []any{cell}}
	return reflected(i, target, Slot{X: cl})
}

// Both adapters run a conversion on each side of an indirect call. The
// conversion functions are derived at link time and have no image payload.
func (s *ReflectSignature) BindInvoker(f *Function) {
	s.invoke = f
	// The receiver and argument slice precede the input and output windows.
	result := 2 + len(s.In)
	f.Operations = []operation{
		{run: func(r []Slot) {
			v := valueAt(r[0])
			s.unpack(v.box.owner, r[2:], sliceOf[Slot](r[1].X), r[1].I != 0)
			r[1] = v.data()
		}},
		{run: func(r []Slot) {
			if len(s.Out) == 0 {
				r[0] = Slot{}
			} else {
				r[0] = packValues(valueAt(r[0]).box.owner, s.Out, r[result:])
			}
		}},
	}
}

func (s *ReflectSignature) BindFactory(f *Function) {
	s.factory = f
	// The capture, callback and argument slice follow the formal parameters.
	cell := len(s.In)
	f.Operations = []operation{
		{run: func(r []Slot) {
			cb := r[cell].X.(*Slot).X.(reflectedCallback)
			r[cell+1] = cb.function
			r[cell+2] = packValues(cb.owner, s.In, r)
		}},
		{run: func(r []Slot) {
			cb := r[cell].X.(*Slot).X.(reflectedCallback)
			cb.unpack(r[cell+3:], sliceOf[Slot](r[cell+2].X), s.Out)
		}},
	}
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
