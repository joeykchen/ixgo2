//go:build !ixgo2_noreflect

package engine

import (
	"reflect"
	"slices"
	"unsafe"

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
			values := data.native()
			reenter = values.reentry(f.callback.invoke)
			defer func() { *values = nativeValues{} }()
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
				args[i] = data.mapArg(entries(arg.X), typ, k.Elem())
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
		if err := data.prepare(args); err != nil {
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
				f.put(i, data.values.pointerResult(v))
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
	values *nativeValues
	rows   slicePlan
	first  borrowedMap
	rest   map[uintptr]borrowedMap
}

// Pointer and slice translation can outlive the call through a callback.
// Keep its state separate so plain arguments and maps need no such storage.
func (b *borrowedArgs) native() *nativeValues {
	if b.values == nil {
		b.values = new(nativeValues)
	}
	return b.values
}

func (b *borrowedArgs) prepare(args []reflect.Value) error {
	if b.values == nil && b.rows == nil && !slices.ContainsFunc(args, func(v reflect.Value) bool {
		return needsBorrow(v.Interface())
	}) {
		return nil
	}
	return b.native().prepare(args, b.rows)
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
	ptr, err := b.native().pointerWith(cell, nativeRef{typ: elem, source: raw}, t.Elem())
	if err != nil {
		panic(err)
	}
	return ptr
}

// Return pointers and callback parameters can refer back to a temporary
// borrowed by this call. Restore the script address before resuming the VM.
func (b *nativeValues) originalPointer(ptr any) (Slot, bool) {
	if b == nil {
		return Slot{}, false
	}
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

func (b *nativeValues) pointerResult(v reflect.Value) Slot {
	if v.IsNil() {
		return Slot{}
	}
	ptr := v.Interface()
	if original, ok := b.originalPointer(ptr); ok {
		return original
	}
	if v.Type().Elem().Kind() == reflect.Struct {
		return Slot{X: newNativeRecord(v)}
	}
	return Slot{X: ptr}
}

// Publish changes on both sides of every callback, even on panic or cancel.
func (b *nativeValues) reentry(invoke callbackInvoker) callbackInvoker {
	return callbackInvoker{invoke.instance, func(cl *Closure, args []Slot) []Slot {
		b.commit()
		defer b.refresh()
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

// The first distinct map needs no alias index.
func (b *borrowedArgs) mapArg(src scriptMap, typ reflect.Type, elem Kind) reflect.Value {
	if src == nil {
		return reflect.Zero(typ)
	}
	if b.first.src == nil {
		b.first = borrowMap(src, typ, elem)
		return b.first.dst
	}
	id := reflect.ValueOf(src).Pointer()
	if reflect.ValueOf(b.first.src).Pointer() == id {
		return b.first.dst
	}
	if old, ok := b.rest[id]; ok {
		return old.dst
	}
	m := borrowMap(src, typ, elem)
	if b.rest == nil {
		b.rest = make(map[uintptr]borrowedMap)
	}
	b.rest[id] = m
	return m.dst
}

func (b *borrowedArgs) commit() {
	if b.values != nil {
		b.values.commit()
	}
	if b.first.src != nil {
		b.first.commit()
	}
	for _, m := range b.rest {
		m.commit()
	}
}

func borrowMap(src scriptMap, typ reflect.Type, elem Kind) borrowedMap {
	m := borrowedMap{src, reflect.MakeMapWithSize(typ, len(src))}
	if !m.transferRows(rowsToHost) {
		src.fillSnapshot(m.dst, elem)
	}
	return m
}

type rowDirection uint8

const (
	rowsToHost rowDirection = iota
	rowsToScript
)

// Use the same scalar slice layouts as direct sequence operations for
// int and string keys. Other borrowed shapes keep the reflected path.
func (m borrowedMap) transferRows(dir rowDirection) bool {
	dst := m.dst.Interface()
	return transferRows[int](m.src, dst, dir) || transferRows[string](m.src, dst, dir)
}

func transferRows[K comparable](src scriptMap, dst any, dir rowDirection) bool {
	switch rows := dst.(type) {
	case map[K][]int:
		copyRows(src, rows, dir)
	case map[K][]byte:
		copyRows(src, rows, dir)
	case map[K][]string:
		copyRows(src, rows, dir)
	case map[K][]float64:
		copyRows(src, rows, dir)
	case map[K][]rune:
		copyRows(src, rows, dir)
	case map[K][]bool:
		copyRows(src, rows, dir)
	default:
		return false
	}
	return true
}

func copyRows[K comparable, T any](src scriptMap, dst map[K][]T, dir rowDirection) {
	if dir == rowsToHost {
		for k, v := range src {
			dst[k.(K)] = sliceOf[T](v.X)
		}
		return
	}
	// Replacing the whole map would invalidate a suspended script range.
	// Element edits are already shared. Only a new slice header needs a box.
	for k, v := range src {
		row, ok := dst[k.(K)]
		if !ok {
			delete(src, k)
			continue
		}
		old := sliceOf[T](v.X)
		if len(old) != len(row) || cap(old) != cap(row) || unsafe.SliceData(old) != unsafe.SliceData(row) {
			src[k] = Slot{X: row}
		}
	}
	if len(src) != len(dst) {
		for k, row := range dst {
			if _, ok := src[k]; !ok {
				src[k] = Slot{X: row}
			}
		}
	}
}

func (m borrowedMap) commit() {
	n := m.dst.Len()
	if n > MaxElements {
		panic("map length exceeds limit")
	}
	if m.transferRows(rowsToScript) {
		return
	}
	// Reuse each lookup for write-back. Keep surviving entries in place:
	// a script range over this map may still be active.
	for k := range m.src {
		if v := m.dst.MapIndex(reflect.ValueOf(k)); v.IsValid() {
			m.src[k] = Slot{X: v.Interface()}
		} else {
			delete(m.src, k)
		}
	}
	// Check size after deleting missing keys to catch equal-size swaps.
	if len(m.src) == n {
		return
	}
	it := m.dst.MapRange()
	for len(m.src) < n && it.Next() {
		k := it.Key().Interface()
		if _, ok := m.src[k]; !ok {
			m.src[k] = Slot{X: it.Value().Interface()}
		}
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
