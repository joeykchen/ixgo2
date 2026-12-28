package engine

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
)

// Method IDs include the declaring package for unexported names. Signature
// identity, like Go's method sets, excludes the receiver.
type MethodKey struct {
	ID        string
	Signature int
}

type MethodImpl struct {
	Body     *Closure
	Direct   *BoundMethod
	Promoted *Closure // call through the declaring receiver, preserving body for defer/go
}

type ReflectInfo struct {
	View         Type
	Fields       []*DynamicType
	Elem, MapKey *DynamicType
	Signature    *ReflectSignature
	Listed       methodList
}

type DynamicType struct {
	ID int
	*ReflectInfo
	Name        string
	Kind        Kind
	Native      bool
	Shape       *RecordShape
	Key         func(Slot) any
	KeyFields   []KeyField
	Methods     map[MethodKey]MethodImpl // non-nil even when all runtime methods are pruned
	NativeCheck *NativeAssertion
	Pointer     Kind // element kind for pointers shared with Go
}

// A script value may be carried by []any through a host. Do not let a
// second instance unwrap its cells or call its code.
type scriptBox struct {
	owner *Instance
	typ   *DynamicType
	value Slot
}

// Interface dispatch and reflection may both reach a boxed value passed
// through a host slice. Validate ownership before exposing its storage.
func (i *Instance) checkedBox(x any) *scriptBox {
	v, _ := x.(*scriptBox)
	if v != nil && v.owner != i {
		panic("interface value belongs to another instance")
	}
	return v
}

func (t *DynamicType) copy(v Slot) Slot {
	if t.Kind == Structure {
		v.X = v.X.(Fields).Clone()
	}
	return v
}

// Keep the stable name with its predicate. Only the name crosses the
// bytecode boundary. Assertions execute without a registry lookup.
type NativeAssertion struct {
	name    string
	accepts func(any) bool
	GoType  reflect.Type // nil for partial views of a native interface
}

func accepts[T any](x any) bool { _, ok := x.(T); return ok }

func nativeInterface[T any](name string) NativeAssertion {
	return NativeAssertion{name, accepts[T], reflect.TypeFor[T]()}
}

var (
	ErrorAssertion        = nativeInterface[error]("error")
	RuntimeErrorAssertion = nativeInterface[runtime.Error]("runtime.Error")
	StringerAssertion     = nativeInterface[fmt.Stringer]("Stringer")
	ConstantAssertion     = NativeAssertion{name: "constant", accepts: isConstant}
	TypeAssertion         = NativeAssertion{name: "Type", accepts: accepts[Type]}
)

var (
	smallBoxedInts   [512]any
	smallBoxedFloats [256]any
	boxedTrue        any = true
	boxedFalse       any = false
)

func init() {
	for i := range smallBoxedInts {
		smallBoxedInts[i] = i - 128
	}
	for i := range smallBoxedFloats {
		smallBoxedFloats[i] = float64(i)
	}
}

func boxSmallFloat(v float64, bits uint64) (any, bool) {
	if v >= 0 && v < float64(len(smallBoxedFloats)) {
		iv := int(v)
		if float64(iv) == v && bits == math.Float64bits(float64(iv)) {
			return smallBoxedFloats[iv], true
		}
	}
	return nil, false
}

// A loop may box the same pointer into the same register. Keep the
// immutable box only while the register itself holds it. The pointed-to
// cell stays live, and boxes retained by earlier calls never change.
func (t *DynamicType) reusePointer(i *Instance, dst, src *Slot) bool {
	// Compare only script addresses. Other backings need not be comparable.
	p, ok := src.X.(*Slot)
	v, _ := dst.X.(*scriptBox)
	if !ok || v == nil || v.owner != i || v.typ != t || v.value.I != src.I || v.value.X != p {
		return false
	}
	*dst = Slot{X: v}
	return true
}

func (t *DynamicType) box(i *Instance, src Slot) Slot {
	if t.Native {
		if src.X == nil {
			return t.boxNativeScalar(nil, src)
		}
		return Slot{X: Value{src, t.Kind}.boxed()}
	}
	if t.Pointer != Void && src.X == nil && src.I == 0 {
		return Slot{X: t.Pointer.nilPointer()}
	}
	return Slot{X: &scriptBox{i, t, t.copy(src)}}
}

// Preserve exact integer and IEEE 754 bit patterns, including signed zero
// and NaN payloads. Each handle keeps the two numeric kinds separate.
type boxCache [16]struct {
	key uint64
	box any
}

func cachedBox[T int | float64](cache **boxCache, key, index uint64, v T) Slot {
	if *cache == nil {
		*cache = new(boxCache)
	}
	e := &(*cache)[index%uint64(len(*cache))]
	if e.box == nil || e.key != key {
		e.key, e.box = key, v
	}
	return Slot{X: e.box}
}

func (t *DynamicType) boxNativeScalar(f *Func, src Slot) Slot {
	switch t.Kind {
	case Integer:
		v := src.I
		if uint(v+128) < uint(len(smallBoxedInts)) {
			return Slot{X: smallBoxedInts[v+128]}
		}
		if f == nil {
			return Slot{X: v}
		}
		return cachedBox(&f.state.intBoxCache, uint64(v), uint64(v), v)
	case Floating:
		v := src.Float()
		bits := math.Float64bits(v)
		if b, ok := boxSmallFloat(v, bits); ok {
			return Slot{X: b}
		}
		if f == nil {
			return Slot{X: v}
		}
		idx := (bits >> 48) ^ (bits >> 32) ^ (bits >> 16) ^ bits
		return cachedBox(&f.state.floatBoxCache, bits, idx, v)
	case Boolean:
		if src.Bool() {
			return Slot{X: boxedTrue}
		}
		return Slot{X: boxedFalse}
	case Text:
		return Slot{X: src.Text()}
	}
	return Slot{X: Value{src, t.Kind}.boxed()}
}

// A type test or a read-only field projection can inspect a boxed record
// without cloning the payload or constructing a zero record on failure.
func (i *Instance) matchRecord(x any, t *DynamicType) (*scriptBox, bool) {
	if v, ok := x.(*scriptBox); ok {
		return v, v.owner == i && v.typ.ID == t.ID
	}
	if s := i.program.code.Exports; s != nil && len(s.Native) != 0 {
		v, ok := i.boxNative(x).(*scriptBox)
		return v, ok && v.owner == i && v.typ.ID == t.ID
	}
	return nil, false
}

func assertValue(x any, k Kind) (Slot, bool) {
	switch k {
	case AnyKind:
		return Slot{X: x}, x != nil
	case ErrorKind:
		err, ok := x.(error)
		return Slot{X: err}, ok
	}
	if x == nil || reflect.TypeOf(x) != k.NativeType() {
		return k.ZeroSlot(nil), false
	}
	return nativeSlot(reflect.ValueOf(x), k), true
}

// Only script types can implement a script interface with no native
// predicate. A registered native value can become one through boxNative.
// Do not call its converter speculatively: it may have side effects.
func (i *Instance) missesInterface(x any) bool {
	_, boxed := x.(*scriptBox)
	return !boxed && i.program.code.Exports.lookup(x) == nil
}

func (t *DynamicType) assert(i *Instance, x any) (Slot, bool) {
	if t.Native {
		return assertValue(x, t.Kind)
	}
	// Explicit []any arguments share host storage. Convert on read only.
	if i.program.code.Exports != nil {
		x = i.boxNative(x)
	}
	if v, ok := x.(*scriptBox); ok && v.owner == i {
		if t.Kind.IsInterface() {
			actual := v.currentType()
			for key := range t.Methods {
				if actual.Methods[key].Body == nil {
					return Slot{}, false
				}
			}
			return Slot{X: v}, true
		}
		if t.ID == v.typ.ID {
			return t.copy(v.value), true
		}
	}
	if t.Pointer != Void && x == t.Pointer.nilPointer() {
		return Slot{}, true
	}
	if t.NativeCheck != nil && t.NativeCheck.accepts(x) {
		return Slot{X: x}, true
	}
	return t.Kind.ZeroSlot(t.Shape), false
}

// Use the same identity for interface equality and Go map keys. Box
// addresses are incidental. A nested uncomparable value stays uncomparable
// so an earlier unequal field can short-circuit a record comparison.
type scriptKey struct {
	owner *Instance
	typ   int
	value any
}

func interfaceKey(x any) any {
	v, ok := x.(*scriptBox)
	if !ok {
		return x
	}
	// Registered values can also arrive directly from Go in an interface.
	// Use their declared Go type as the key without exposing script methods.
	if b := v.owner.registeredType(v.typ); b != nil {
		return b.convert(v.value, v.typ.Kind)
	}
	var key any = []struct{}(nil)
	if v.typ.Key != nil {
		key = v.typ.Key(v.value)
	}
	return scriptKey{v.owner, v.typ.ID, key}
}

func interfaceEqual(a, b any) bool {
	x, ax := a.(*scriptBox)
	y, by := b.(*scriptBox)
	if ax != by {
		return interfaceKey(a) == interfaceKey(b)
	}
	if !ax {
		return a == b
	}
	if x.typ.ID != y.typ.ID || x.owner != y.owner {
		return false
	}
	// A wrapper's zero payload and its explicit native zero represent the
	// same Go value. Interface comparisons must agree with map keys.
	if x.typ.Kind == Structure {
		if b := x.owner.registeredType(x.typ); b.wrapped() {
			return b.convert(x.value, Structure) == b.convert(y.value, Structure)
		}
	}
	if x.typ.Key == nil {
		panic(runtimeFault("runtime error: comparing uncomparable type " + x.typ.Name))
	}
	return x.typ.Key(x.value) == y.typ.Key(y.value)
}

// The method table is unordered. Report the first missing method by name
// only when a failed assertion needs a diagnostic.
func (t *DynamicType) missingMethod(actual *DynamicType) string {
	if !t.Kind.IsInterface() {
		return ""
	}
	var missing string
	for m := range t.Methods {
		if actual != nil && actual.Methods[m].Body != nil {
			continue
		}
		name := m.ID[strings.LastIndexByte(m.ID, '.')+1:]
		if missing == "" || name < missing {
			missing = name
		}
	}
	return missing
}

// The general conversion message uses reflection's spaced spelling.
// A missing-method diagnostic uses the target's source type instead.
func assertionName(name string) string {
	kind, body, ok := strings.Cut(name, "{")
	if !ok || kind != "interface" && kind != "struct" {
		return name
	}
	if body == "}" {
		return kind + " {}"
	}
	return kind + " { " + strings.TrimSuffix(body, "}") + " }"
}

// Observers see the failed type check before a more specific explanation.
// Only the final diagnostic can be replaced or recovered. A comma-ok
// assertion reports the same sequence without unwinding the frame.
func (f *Func) failedAssertion(fn *Function, pc int, target *DynamicType, x any, source string, comma bool) {
	report := func(fault runtimeFault) {
		if f.state.Instance.onPanic != nil {
			f.observePanic(PanicInfo{DebugInfo: fn.debugInfo(pc), CommaOK: comma, Value: fault})
		}
	}
	initial, final := target.assertionError(x, source)
	if initial != "" {
		report(initial)
	}
	if !comma {
		panic(final)
	}
	report(final)
}

func (t *DynamicType) assertionError(x any, source string) (initial, final runtimeFault) {
	if x == nil {
		return "", runtimeFault("interface conversion: " + assertionName(source) + " is nil, not " + assertionName(t.Name))
	}
	var actual *DynamicType
	var got string
	if v, ok := x.(*scriptBox); ok {
		actual, got = v.currentType(), v.typ.Name
	} else {
		got = fmt.Sprintf("%T", x)
	}
	const prefix = "runtime error: interface conversion: "
	msg := prefix + assertionName(source) + " is " + assertionName(got) + ", not " + assertionName(t.Name)
	if missing := t.missingMethod(actual); missing != "" {
		return runtimeFault(msg), runtimeFault(prefix + got + " is not " + t.Name + ": missing method " + missing)
	}
	if actual != nil && got == t.Name {
		return runtimeFault(msg), runtimeFault(msg + " (types from different scopes)")
	}
	return "", runtimeFault(msg)
}

func (t *DynamicType) hasView() bool { return t != nil && t.ReflectInfo != nil && t.View != nil }

// Consult the receiver's current method table without mutating a shared
// descriptor or allocating a new box on every interface call.
func (v *scriptBox) currentType() *DynamicType {
	if live := v.owner.program.code.ReplTypes; live != nil {
		if typ := live[v.typ.ID]; typ != nil {
			return typ
		}
	}
	return v.typ
}

// Atomic values check type identity without comparing the stored data,
// which can be uncomparable and need not carry reflection metadata.
func sameDynamicType(a, b any) bool {
	return dynamicTypeKey(a) == dynamicTypeKey(b)
}

func dynamicTypeKey(v any) any {
	box, ok := v.(*scriptBox)
	if !ok {
		return reflect.TypeOf(v)
	}
	// A nil script pointer may be boxed as its native typed nil.
	if p := box.typ.Pointer.nilPointer(); p != nil {
		return reflect.TypeOf(p)
	}
	if b := box.owner.registeredType(box.typ); b != nil {
		return b.Typ
	}
	return scriptKey{owner: box.owner, typ: box.typ.ID}
}
