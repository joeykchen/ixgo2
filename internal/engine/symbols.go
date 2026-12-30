package engine

import (
	"fmt"
	"go/constant"
	"go/token"
	"reflect"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

// Host lookup never retains the type checker or a package's AST.
type HostSymbols struct {
	Externals    map[Reg]bool
	Declarations map[string]Symbol
	Aliases      map[string]string
	Constants    map[string]constant.Value
	Types        map[string]ReceiverType
	Methods      map[*Function]string
}

func NewHostSymbols(declarations, aliases int) *HostSymbols {
	return &HostSymbols{
		Declarations: make(map[string]Symbol, declarations),
		Aliases:      make(map[string]string, aliases),
		Constants:    make(map[string]constant.Value),
		Types:        make(map[string]ReceiverType),
		Methods:      make(map[*Function]string),
	}
}

type ReceiverType struct {
	View        Type
	Direct, Ptr *DynamicType
	Fields      []Kind
}

// Symbol identifies a declaration without retaining its Go type checker.
// Kind is token.CONST, token.TYPE, token.FUNC or token.VAR.
type Symbol struct {
	Name, PackagePath string
	Kind              token.Token
}

// GetSymbol looks up a source declaration, including generic declarations
// that do not have a runtime value. Enable ExposeMethods when compiling.
// The root accepts unqualified names. For reachable source packages use
// "import/path.Name" or "package.Name" when the package name is unique.
func (p *Program) GetSymbol(name string) (Symbol, bool) {
	if p == nil || p.code.Symbols == nil {
		return Symbol{}, false
	}
	sym, ok := p.code.Symbols.Declarations[p.code.Symbols.Key(name)]
	return sym, ok
}

// Each declaration has one canonical key. Resolve only the package portion:
// an import path can itself contain dots.
func (s *HostSymbols) Key(name string) string {
	if s != nil {
		if j := strings.LastIndexByte(name, '.'); j > 0 {
			if prefix, ok := s.Aliases[name[:j]]; ok {
				return prefix + name[j+1:]
			}
		}
	}
	return name
}

// Const retrieves the exact value of a source package constant when ExposeMethods is set.
func (p *Program) Const(name string) (constant.Value, bool) {
	if p.code.Symbols == nil {
		return nil, false
	}
	v, ok := p.code.Symbols.Constants[p.code.Symbols.Key(name)]
	return v, ok
}

func (p *Program) receiverType(name string) ReceiverType {
	if p.code.Symbols == nil {
		return ReceiverType{}
	}
	return p.code.Symbols.Types[p.code.Symbols.Key(name)]
}

// Type resolves source scalar and flat record aliases when ExposeMethods is set.
func (p *Program) Type(name string) (Type, bool) {
	v := p.receiverType(name).View
	return v, v != nil
}

// Named constructs a receiver for BindMethod. Use a leading * to allocate a pointer.
func (i *Instance) Named(name string, v Value) (Value, error) {
	base, ptr := strings.CutPrefix(name, "*")
	sym := i.program.receiverType(base)
	if sym.Direct == nil || v.k != sym.Direct.Kind {
		return Value{}, fmt.Errorf("invalid receiver %s for %s", v.Type(), name)
	}
	src := v.plainSlot()
	if v.k == Structure {
		data, err := v.recordSlot(sym.Fields)
		if err != nil {
			return Value{}, err
		}
		src = data
	}
	box := &scriptBox{i, sym.Direct, src}
	if ptr {
		box.typ, box.value = sym.Ptr, Slot{X: &src}
	}
	return i.expose(Slot{X: box}, AnyKind)
}

// ReceiverField snapshots a directly declared, exported scalar field of
// a receiver owned by this instance. Named fields use their underlying
// Go type. Access must be serialized with script execution.
func (i *Instance) ReceiverField(receiver any, name string) (Value, bool) {
	v, _ := receiver.(*scriptBox)
	if !token.IsExported(name) || len(i.exposedMethods(v)) == 0 {
		return Value{}, false
	}
	typ := v.currentType()
	for _, r := range i.program.code.Symbols.Types {
		if typ != r.Direct && typ != r.Ptr {
			continue
		}
		for j, k := range r.Fields {
			if !k.IsScalar() || reflectx.FieldAt(r.View, j).Name != name {
				continue
			}
			src := &v.value
			if typ == r.Ptr {
				src = resolvePointer(nil, src.X, src.I)
				if src == nil {
					return Value{}, false
				}
			}
			return Value{storage.Read(src.X.(Fields)[j]), k}, true
		}
		break
	}
	return Value{}, false
}

// A nil function denotes a global slot.
type ResultSite struct {
	Fn    *Function
	Index int
}

type nativeExports struct {
	Results map[ResultSite]*NativeBinding
	Boxes   map[*DynamicType]*NativeBinding
	Native  map[reflect.Type]*DynamicType
}

// Preserve a scalar's reference payload alongside its native type at the host boundary.
type NativeBinding struct {
	Typ     reflect.Type
	Adapter *hostabi.ValueType
	payload any
}

func NativeField(name string, tag reflect.StructTag, k Kind) reflect.StructField {
	return reflect.StructField{Name: name, Tag: tag, Type: k.NativeType()}
}

func NewNativeExports() *nativeExports {
	return &nativeExports{
		Results: make(map[ResultSite]*NativeBinding),
		Boxes:   make(map[*DynamicType]*NativeBinding),
		Native:  make(map[reflect.Type]*DynamicType),
	}
}

func (s *nativeExports) annotate(v *Value, fn *Function) {
	if v.k == Tuple {
		values := v.Results()
		for j := range values {
			s.tag(&values[j], fn, j)
		}
	} else if v.k != Void {
		s.tag(v, fn, 0)
	}
}

func (s *nativeExports) tag(v *Value, fn *Function, j int) {
	if t := s.Results[ResultSite{fn, j}]; t != nil {
		if v.slot.X != nil {
			t = &NativeBinding{Typ: t.Typ, payload: v.slot.X}
		}
		v.slot.X = t
	}
}

func (i *Instance) registeredType(t *DynamicType) *NativeBinding {
	if i == nil || i.program.code.Exports == nil {
		return nil
	}
	return i.program.code.Exports.Boxes[t]
}

// An opaque value keeps its script methods even if it also has a data binding.
func (i *Instance) boxBinding(v *scriptBox) *NativeBinding {
	if b := i.registeredType(v.typ); b != nil && v.owner == i && len(i.exposedMethods(v)) == 0 {
		return b
	}
	return nil
}

// Only the payload is stored in script memory. It has no field-wise
// correspondence to the native struct, even when the field count agrees.
func (s *NativeBinding) wrapped() bool {
	return s != nil && s.Adapter != nil && !s.Adapter.Record
}

func (s *NativeBinding) convert(data Slot, k Kind) any {
	if k == Structure {
		if s.wrapped() {
			w := s.Adapter
			payload := storage.Read(data.X.(Fields)[0]).X
			if w.Unpack != nil {
				return w.Unpack(payload)
			}
			if payload == nil {
				return reflect.Zero(w.Type).Interface()
			}
			if reflect.TypeOf(payload) != w.Type {
				panic(fmt.Sprintf("ixgo2: invalid wrapped %s", w.Type))
			}
			return payload
		}
		return recordValue(data, s.Typ).Interface()
	}
	return reflect.ValueOf(Value{data, k}.underlyingValue()).Convert(s.Typ).Interface()
}

// Remove host-only scalar metadata and bound handles before reentry.
func (v Value) plainSlot() Slot {
	if t, ok := v.slot.X.(*NativeBinding); ok {
		v.slot.X = t.payload
	} else if v.k == Callable && v.slot.X != nil {
		v.slot.X = v.Func().state.env
	}
	return v.slot
}

// Match the exact host type in the receiving program. Never borrow
// descriptors or method closures from a different compiled program.
func (s *nativeExports) lookup(x any) *DynamicType {
	if s == nil || len(s.Native) == 0 {
		return nil
	}
	return s.Native[reflect.TypeOf(x)]
}

func (i *Instance) boxNative(x any) any {
	s := i.program.code.Exports
	d := s.lookup(x)
	if d == nil {
		return x
	}
	if b := s.Boxes[d]; b.wrapped() {
		if pack := b.Adapter.Pack; pack != nil {
			x = pack(x)
		}
		return &scriptBox{i, d, Slot{X: Fields{{X: x}}}}
	}
	v := reflect.ValueOf(x)
	if d.Kind == Structure {
		return &scriptBox{i, d, recordSnapshot(v)}
	}
	return d.box(i, scalarSlot(v)).X
}

// Non-interface parameters and globals continue to use plain slots.
func (i *Instance) inputSlot(v Value) Slot {
	switch v.k {
	case AnyKind:
		v.slot.X = i.boxNative(v.slot.X)
	case HostPointer:
		if nilHostPointer(v.slot.X) {
			return Slot{}
		} else if p := i.addresses[v.slot.X]; p != nil {
			v.slot.X = p
		}
	}
	return v.plainSlot()
}

// A variadic any argument can be a plain host value or an unboxed result.
func (i *Instance) interfaceArg(v Value) (any, bool) {
	switch {
	case v.k == Void || v.k == Tuple || v.k == Callable || v.k.ScriptOnly():
		return nil, false
	case v.k == AnyKind:
		return i.boxNative(v.slot.X), true
	case v.k.IsMap():
		// A snapshot would silently break aliasing with the caller.
		if !v.k.ScalarMap() || v.slot.X != nil && Kind(v.slot.I) != v.k {
			return nil, false
		}
		return v.boxed(), true
	}
	if t, ok := v.slot.X.(*NativeBinding); ok && i.program.code.Exports != nil {
		if d := i.program.code.Exports.Native[t.Typ]; d != nil {
			return d.box(i, v.plainSlot()).X, true
		}
	}
	return v.underlyingValue(), true
}
