//go:build !ixgo2_noreflect

package engine

import (
	"reflect"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
)

// A cold binding pays for reflect.Call, but uses exactly the same argument
// windows, variadic packing, and result ordering as a generated adapter.
func reflectInvoker(rv reflect.Value, p *hostLayout) HostInvoker {
	t := rv.Type()
	// Resolve the storage needed for pointer and slice write-back once.
	var descriptors []*DynamicType
	var hasRows bool
	for i, k := range p.In {
		if k != PointerKind && k != ReferenceSlice {
			continue
		}
		if descriptors == nil {
			descriptors = make([]*DynamicType, len(p.In))
		}
		hasRows = hasRows || k == ReferenceSlice
		descriptors[i] = hostDescriptor(t.In(i))
	}
	return func(f CallFrame) {
		var data borrowedArgs
		var reenter callbackInvoker
		if f.callback != nil {
			reenter = data.reentry(f.callback.invoke)
			defer func() { data = borrowedArgs{} }()
		}
		// The row write-back plan retains pointers to argument slots.
		// Only take those addresses through the heap-backed slice.
		in := p.In
		var args, heapArgs []reflect.Value
		if hasRows {
			heapArgs = make([]reflect.Value, len(in))
			args = heapArgs
		} else {
			args = reflectArgs(len(in))
		}
		for i, k := range in {
			typ := t.In(i)
			arg := *f.arg(i)
			switch {
			case f.callback != nil && p.Callbacks[i] != nil:
				// Capture the closure, never the caller's register window.
				cl, _ := arg.X.(*Closure)
				args[i] = wrapCallback(p.Callbacks[i], cl, reenter)
			case k == PointerKind:
				args[i] = data.pointerArg(arg, typ, descriptors[i])
			case k == ReferenceSlice:
				data.sliceArg(&heapArgs[i], arg, typ, descriptors[i])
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
		if err := data.prepare(args, data.rows); err != nil {
			panic(err)
		}
		defer data.commit()
		var results []reflect.Value
		if f.site.Variadic {
			results = rv.CallSlice(args)
		} else {
			results = rv.Call(args)
		}
		for i, v := range results {
			switch p.Out[i] {
			case Callable:
				f.put(i, functionResult(p.Functions[i], v))
			case PointerKind:
				f.put(i, data.pointerResult(v))
			case Structure:
				f.put(i, recordSnapshot(v))
			default:
				f.put(i, nativeSlot(v, p.Out[i]))
			}
		}
	}
}

// A returned function owns its Go closure, never the host call's frame.
func functionResult(p *hostLayout, v reflect.Value) Slot {
	if v.IsNil() {
		return Slot{}
	}
	if call := Adapt(v.Interface()).Call; call != nil {
		return Slot{X: call}
	}
	invoke, site := reflectInvoker(v, p), hostSite(p, EffectUnknown)
	return Slot{X: adapter(func(r []Slot, d, x, y Reg) {
		invoke(CallFrame{regs: r, site: site.at(d, x, y), layout: p})
	})}
}

func wrapCallback(p *hostLayout, cl *Closure, invoke callbackInvoker) reflect.Value {
	if cl == nil {
		return reflect.Zero(p.Type)
	}
	return reflect.MakeFunc(p.Type, func(values []reflect.Value) []reflect.Value {
		args := make([]Slot, len(values))
		for j, v := range values {
			kind := p.In[j]
			args[j] = invoke.input(kind, reflectedArgument(v, kind))
		}
		result := invoke.call(cl, args)
		out := make([]reflect.Value, len(p.Out))
		for j, k := range p.Out {
			if k == Callable {
				next, _ := result[j].X.(*Closure)
				out[j] = wrapCallback(p.Functions[j], next, invoke)
			} else if k == Structure {
				out[j] = recordValue(result[j], p.Type.Out(j))
			} else {
				out[j] = Value{result[j], k}.reflectValue(p.Type.Out(j))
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

// Contract methods require reflected adapters. The noreflect build exposes none.
func ContractMethods(b Bindings) map[string]reflect.Method {
	return hostabi.ContractMethods(b)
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
	raw.X = elementPointer(raw.X)
	if raw.I == 0 && reflect.TypeOf(raw.X) == t {
		return reflect.ValueOf(raw.X)
	}
	cell := stableCell(raw)
	if cell == nil {
		panic("ixgo2: cannot borrow this pointer")
	}
	ptr, err := b.pointerWith(cell, nativeRef{typ: elem, source: raw}, t.Elem())
	if err != nil {
		panic(err)
	}
	return ptr
}

// Return pointers and callback parameters can refer back to a temporary
// borrowed by this call. Restore the script address before resuming the VM.
func (b *borrowedArgs) originalPointer(ptr any) (Slot, bool) {
	for ref := range b.all {
		if ref.ptr.Interface() == ptr {
			return ref.source, true
		}
		if ref.typ != nil && ref.typ.Kind == Structure {
			if field, ok := borrowedField(ref.ptr.Elem(), ref.source, ptr); ok {
				return field, true
			}
		}
	}
	return Slot{}, false
}

// A host may derive &record.Field without borrowing that field separately.
// Follow only embedded records, using the same path as OpFieldAddr.
func borrowedField(record reflect.Value, base Slot, ptr any) (Slot, bool) {
	for j := range record.NumField() {
		v := record.Field(j)
		if !v.CanInterface() {
			continue
		}
		addr := fieldAddress(base, j)
		if v.Addr().Interface() == ptr {
			return addr, true
		}
		if v.Kind() == reflect.Struct {
			if found, ok := borrowedField(v, addr, ptr); ok {
				return found, true
			}
		}
	}
	return Slot{}, false
}

func (b *borrowedArgs) pointerResult(v reflect.Value) Slot {
	if v.IsNil() {
		return Slot{}
	}
	if original, ok := b.originalPointer(v.Interface()); ok {
		return original
	}
	if v.Type().Elem().Kind() == reflect.Struct {
		return Slot{X: newNativeRecord(v)}
	}
	return Slot{X: v.Interface()}
}

// Publish changes on both sides of every callback, even on panic or cancel.
func (b *borrowedArgs) reentry(invoke callbackInvoker) callbackInvoker {
	return callbackInvoker{invoke.instance, func(cl *Closure, args []Slot) []Slot {
		b.nativeValues.commit()
		defer b.nativeValues.refresh()
		for j, k := range cl.Fn.Params {
			if k != PointerKind && k != AnyKind {
				continue
			}
			ptr := args[j].X
			original, ok := b.originalPointer(ptr)
			if !ok {
				continue
			}
			if k == PointerKind {
				args[j] = original
			} else if t := invoke.instance.program.code.Reflected[reflect.TypeOf(ptr)]; t != nil && t.NilPointer != nil {
				args[j] = t.box(invoke.instance, original)
			}
		}
		return invoke.call(cl, args)
	}}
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

const nativeMethods = true

func nativeMethodCount(t reflect.Type) int { return t.NumMethod() }

func nativeMethodAt(t reflect.Type, index int) reflect.Method { return t.Method(index) }

func nativeMethodByName(t reflect.Type, name string) (reflect.Method, bool) {
	return t.MethodByName(name)
}

func (i *Instance) nativeTypeMethod(m reflect.Method) Slot {
	fn := valueView{native: m.Func, owner: i}
	return methodSlot(m.Name, m.PkgPath, m.Type, fn.slot(), m.Index)
}
