//go:build !ixgo2_noreflect

package engine

import (
	"reflect"

	hostabi "github.com/goplus/ixgo2/internal/host"
)

// A cold binding pays for reflect.Call, but uses exactly the same argument
// windows, variadic packing, and result ordering as a generated adapter.
func reflectInvoker(rv reflect.Value, p *hostLayout) HostInvoker {
	t := rv.Type()
	invoke := rv.Call
	if t.IsVariadic() {
		invoke = rv.CallSlice
	}
	// Resolve the storage needed for pointer and slice write-back once.
	var descriptors []*DynamicType
	for i, k := range p.in {
		if k != PointerKind && k != ReferenceSlice {
			continue
		}
		if descriptors == nil {
			descriptors = make([]*DynamicType, len(p.in))
		}
		descriptors[i] = hostDescriptor(t.In(i))
	}
	return func(f CallFrame) {
		var data borrowedArgs
		var reenter callbackInvoker
		if f.callback != nil {
			reenter = data.reentry(f.callback.invoke)
			defer func() { data = borrowedArgs{} }()
		}
		args := make([]reflect.Value, len(p.in))
		for i, k := range p.in {
			typ := t.In(i)
			arg := *f.arg(i)
			switch {
			case f.callback != nil && p.callbacks[i] != nil:
				// Capture the closure, never the caller's register window.
				cl, _ := arg.X.(*Closure)
				args[i] = p.callbacks[i].wrap(typ, cl, reenter)
			case k == PointerKind:
				args[i] = data.pointerArg(arg, typ, descriptors[i])
			case k == ReferenceSlice:
				data.sliceArg(&args[i], arg, typ, descriptors[i])
			case k.IsMap() && !k.ScalarMap():
				args[i] = data.mapArg(Value{arg, k})
			case k == AnySlice:
				args[i] = reflectAny(sliceOf[any](arg.X))
			case k == AnyKind || k == InterfaceKind:
				args[i] = reflectAny(f.Any(i))
				if k == InterfaceKind && arg.X == nil {
					args[i] = reflect.Zero(typ)
				}
			case k == Structure:
				args[i] = recordValue(arg, typ)
			default:
				args[i] = Value{arg, k}.reflectValue(typ)
			}
		}
		data.mustPrepare(args, data.rows)
		defer data.commit()
		for i, v := range invoke(args) {
			switch p.out[i] {
			case Callable:
				f.put(i, p.functions[i].functionResult(v))
			case PointerKind:
				f.put(i, data.pointerResult(v))
			case Structure:
				f.put(i, recordSlot(v, false))
			default:
				f.put(i, nativeSlot(v, p.out[i]))
			}
		}
	}
}

// A returned function owns its Go closure, never the host call's frame.
func (p *hostLayout) functionResult(v reflect.Value) Slot {
	if v.IsNil() {
		return Slot{}
	}
	if call := Adapt(v.Interface()).Call; call != nil {
		return Slot{X: call}
	}
	invoke, site := reflectInvoker(v, p), p.site(EffectUnknown)
	return Slot{X: adapter(func(r []Slot, d, x, y Reg) {
		invoke(CallFrame{regs: r, site: site.at(d, x, y), layout: p})
	})}
}

func (p *hostLayout) wrap(t reflect.Type, cl *Closure, invoke callbackInvoker) reflect.Value {
	if cl == nil {
		return reflect.Zero(t)
	}
	return reflect.MakeFunc(t, func(values []reflect.Value) []reflect.Value {
		args := make([]Slot, len(values))
		for j, v := range values {
			switch p.in[j] {
			case PointerKind:
				args[j] = hostAddressSlot(v)
			case Structure:
				args[j] = recordSlot(v, false)
			default:
				args[j] = nativeSlot(v, p.in[j])
			}
		}
		result := invoke(cl, args)
		out := make([]reflect.Value, len(p.out))
		for j, k := range p.out {
			if k == Callable {
				next, _ := result[j].X.(*Closure)
				out[j] = p.functions[j].wrap(t.Out(j), next, invoke)
			} else if k == Structure {
				out[j] = recordValue(result[j], t.Out(j))
			} else {
				out[j] = Value{result[j], k}.reflectValue(t.Out(j))
			}
		}
		return out
	})
}

func hostDescriptor(t reflect.Type) *DynamicType {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Slice {
		elem := &DynamicType{Kind: storedArrays[t.Elem().Elem().Kind()].Slice}
		return &DynamicType{Kind: ReferenceSlice, ReflectInfo: &ReflectInfo{Elem: elem}}
	}
	if t.Kind() != reflect.Struct {
		return &DynamicType{Kind: hostScalar(t)}
	}
	d := &DynamicType{Kind: Structure, ReflectInfo: &ReflectInfo{View: t}}
	for j := range t.NumField() {
		d.Fields = append(d.Fields, hostDescriptor(t.Field(j).Type))
	}
	return d
}

// Recompute the permitted set on reload using the current host registrations.
// The synthetic name cannot collide with a Go identifier.
func ContractMethods(b Bindings) map[string]reflect.Method {
	var interfaces []reflect.Type
	for _, v := range b {
		t, ok := v.(reflect.Type)
		if ok && t.Kind() == reflect.Interface && t.NumMethod() > 0 && t.PkgPath() != "" {
			interfaces = append(interfaces, t)
		}
	}
	if len(interfaces) == 0 {
		return nil
	}
	out := make(map[string]reflect.Method)
	for _, v := range b {
		t, ok := v.(reflect.Type)
		if !ok || t.Kind() != reflect.Struct || !hostabi.Reflected.Accepts(t, true) {
			continue
		}
		ptr := reflect.PointerTo(t)
		for _, iface := range interfaces {
			if !ptr.Implements(iface) {
				continue
			}
			for f := range iface.Methods() {
				name := f.Name
				method, ok := t.MethodByName(name)
				if !ok {
					method, ok = ptr.MethodByName(name)
				}
				if ok && method.IsExported() {
					key := "#" + t.PkgPath() + "." + t.Name() + "." + name
					out[key] = method
				}
			}
		}
	}
	return out
}

// Pointers and container headers are borrowed for this invocation only.
// The leaf slices already have a native backing array. Preserve that array
// while translating and writing back the outer container, even on panic.
type borrowedArgs struct {
	nativeValues
	maps map[uintptr]borrowedMap
	rows slicePlan
}

func (b *borrowedArgs) pointerArg(raw Slot, t reflect.Type, elem *DynamicType) reflect.Value {
	if raw.I < 0 {
		panic("ixgo2: cannot borrow a register address")
	}
	if raw.X == nil {
		return reflect.Zero(t)
	}
	if raw.I == 0 && reflect.TypeOf(raw.X) == t {
		return reflect.ValueOf(raw.X)
	}
	cell := stableCell(raw)
	if cell == nil {
		panic("ixgo2: cannot borrow this pointer")
	}
	ptr, err := b.pointerWith(cell, elem, nil, t.Elem())
	if err != nil {
		panic(err)
	}
	ref := b.refs[cell]
	ref.source = raw
	b.refs[cell] = ref
	return reflect.ValueOf(ptr)
}

func hostAddressSlot(v reflect.Value) Slot {
	if v.IsNil() {
		return Slot{}
	}
	return Slot{X: v.Interface()}
}

func (b *borrowedArgs) pointerResult(v reflect.Value) Slot {
	for _, ref := range b.refs {
		if ref.source.X != nil && ref.ptr.Interface() == v.Interface() {
			return ref.source
		}
	}
	if !v.IsNil() && v.Type().Elem().Kind() == reflect.Struct {
		r := recordSlot(v.Elem(), true)
		return Slot{X: &r}
	}
	return hostAddressSlot(v)
}

// Publish changes on both sides of every callback, even on panic or cancel.
func (b *borrowedArgs) reentry(invoke callbackInvoker) callbackInvoker {
	return func(cl *Closure, args []Slot) []Slot {
		b.nativeValues.commit()
		defer b.nativeValues.refresh()
		return invoke(cl, args)
	}
}

type borrowedMap struct {
	src scriptMap
	dst reflect.Value
}

func (b *borrowedArgs) mapArg(v Value) reflect.Value {
	src := entries(v.slot.X)
	if src == nil {
		return reflect.ValueOf(v.mapSnapshot())
	}
	id := reflect.ValueOf(src).Pointer()
	if old, ok := b.maps[id]; ok {
		return old.dst
	}
	dst := reflect.ValueOf(v.mapSnapshot())
	if b.maps == nil {
		b.maps = make(map[uintptr]borrowedMap)
	}
	b.maps[id] = borrowedMap{src, dst}
	return dst
}

func (m borrowedMap) commit() {
	if m.dst.Len() > MaxElements {
		panic("map length exceeds limit")
	}
	for k := range m.src {
		if !m.dst.MapIndex(reflect.ValueOf(k)).IsValid() {
			delete(m.src, k)
		}
	}
	it := m.dst.MapRange()
	for it.Next() {
		m.src[it.Key().Interface()] = Slot{X: it.Value().Interface()}
	}
}

func (b *borrowedArgs) sliceArg(dst *reflect.Value, raw Slot, t reflect.Type, desc *DynamicType) {
	rows := sliceOf[Slot](raw.X)
	*dst = reflect.Zero(t)
	if rows == nil {
		return
	}
	if cap(rows) == 0 {
		*dst = reflect.MakeSlice(t, 0, 0)
		return
	}
	b.rows.add(reflect.ValueOf(rows), t, borrowedType{typ: desc}, dst)
}

func (b *borrowedArgs) commit() {
	b.nativeValues.commit()
	for _, m := range b.maps {
		m.commit()
	}
}
