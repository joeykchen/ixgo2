package engine

import (
	"cmp"
	"fmt"
	"go/token"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

type imageMethod struct {
	ID        string
	Signature int
	Function  int
	Direct    bool
	Adapter   *methodLayout
}

type ImageDynamic struct {
	ID                 int
	Name               string
	Kind               Kind
	Native, Comparable bool
	Methods            []imageMethod
	Listed             []bytecode.MethodWrapper
	Check              string
	Pointer            Kind
	Shape              ImageRecord
	Fields             []KeyField
}

func (t *DynamicType) saveImage(p *Program) (*ImageDynamic, error) {
	if t == nil || t.hasView() && p.code.Reflected[t.View] != t {
		return nil, fmt.Errorf("ixgo2: unsupported type descriptor")
	}
	out := &ImageDynamic{ID: t.ID, Name: t.Name, Kind: t.Kind, Native: t.Native, Comparable: t.Key != nil}
	out.Fields = t.KeyFields
	if t.Shape != nil {
		rows, err := t.Shape.SaveImage()
		if err != nil {
			return nil, err
		}
		out.Shape = rows
	}
	if t.NativeCheck != nil {
		out.Check = t.NativeCheck.name
	}
	if t.NilPointer != nil {
		if !nilHostPointer(t.NilPointer) {
			return nil, fmt.Errorf("ixgo2: invalid typed nil")
		}
		elem, err := pointerKindOf(reflect.TypeOf(t.NilPointer))
		if err != nil {
			return nil, err
		}
		out.Pointer = elem
	}
	if t.ReflectInfo != nil {
		for _, m := range t.Listed {
			if m.Signature != nil || m.Abstract != nil || m.Expr != nil || m.Target != nil {
				if t.View == nil {
					return nil, fmt.Errorf("ixgo2: incomplete reflected method %s", m.Name)
				}
				continue
			}
			if p.code.Symbols == nil || m.Wrapper == nil || m.Wrapper.Module != p || m.Wrapper.Name != m.Name {
				return nil, fmt.Errorf("ixgo2: cannot save wrapper for %s", m.Name)
			}
			out.Listed = append(out.Listed, bytecode.MethodWrapper{Function: m.Wrapper.ID, Identity: p.code.Symbols.Methods[m.Wrapper]})
		}
	}
	// A present but empty list preserves NativeValue's encoder hook when
	// no script interface reaches any of the concrete methods.
	if t.Methods != nil {
		out.Methods = make([]imageMethod, 0, len(t.Methods))
	}
	for key, impl := range t.Methods {
		target, err := p.imageTarget(impl.Body)
		if err != nil {
			return nil, err
		}
		m := imageMethod{ID: key.ID, Signature: key.Signature, Function: target}
		if impl.Direct != nil {
			m.Adapter = &impl.Direct.methodLayout
		}
		out.Methods = append(out.Methods, m)
		// The ordinary wrapper follows its source fallback in the same wire
		// format. Keep their relative order for deterministic relinking.
		if impl.Promoted != nil {
			caller, err := p.imageTarget(impl.Promoted)
			if err != nil {
				return nil, err
			}
			out.Methods = append(out.Methods, imageMethod{ID: key.ID, Signature: key.Signature, Direct: true, Function: caller})
		}
	}
	slices.SortStableFunc(out.Methods, func(a, b imageMethod) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Signature, b.Signature))
	})
	return out, nil
}

func imageAssertion(name string) *NativeAssertion {
	if s := streamMethods[name]; s != nil {
		return &s.NativeAssertion
	}
	for _, a := range []*NativeAssertion{&ErrorAssertion, &RuntimeErrorAssertion, &StringerAssertion, &ConstantAssertion, &TypeAssertion} {
		if a.name == name {
			return a
		}
	}
	return nil
}

// A promoted call and its source fallback have the same outer signature.
// Only the implementation inside the wrapper may differ.
func (m MethodImpl) acceptsPromotion(next *Closure, receiver Kind) bool {
	if next == nil || m.Body == nil || m.Direct != nil || m.Promoted != nil {
		return false
	}
	a, b := m.Body.Fn, next.Fn
	return a != b && a.MethodWrap && b.MethodWrap && a.Name == b.Name &&
		len(a.Params) > 0 && a.Params[0] == receiver &&
		slices.Equal(a.Params, b.Params) && slices.Equal(a.Results, b.Results)
}

func (v *ImageDynamic) Restore(p *Program, bindings Bindings) (*DynamicType, error) {
	if v.Native && v.Kind.IsMap() && !v.Kind.ScalarMap() {
		return nil, fmt.Errorf("ixgo2: invalid native map")
	}
	t := &DynamicType{ID: v.ID, Name: v.Name, Kind: v.Kind, Native: v.Native}
	if len(v.Listed) > 0 {
		if p.code.Symbols == nil {
			return nil, fmt.Errorf("ixgo2: missing method symbols")
		}
		t.ReflectInfo = &ReflectInfo{}
		for _, m := range v.Listed {
			id := m.Function
			if int(id) >= len(p.code.Funcs) || !p.code.Funcs[id].MethodWrap || !token.IsExported(p.code.Funcs[id].Name) {
				return nil, fmt.Errorf("ixgo2: invalid method wrapper %d", id)
			}
			f := p.code.Funcs[id]
			p.code.Symbols.Methods[f] = m.Identity
			t.Listed = append(t.Listed, ReflectedMethod{Name: f.Name, Wrapper: f})
		}
	}
	if v.Check != "" {
		t.NativeCheck = imageAssertion(v.Check)
		if !v.Kind.IsInterface() || v.Native || t.NativeCheck == nil {
			return nil, fmt.Errorf("ixgo2: invalid interface check")
		}
	}
	if k := v.Pointer; k != Void {
		typ := pointerType(k)
		if v.Kind != PointerKind || v.Native || typ == nil {
			return nil, fmt.Errorf("ixgo2: invalid nil pointer")
		}
		t.NilPointer = reflect.Zero(typ).Interface()
	}
	k := v.Kind
	shape, err := v.Shape.restoreShape(k)
	if err != nil {
		return nil, err
	}
	t.Shape = shape
	if v.Comparable {
		if !k.validKey(v.Fields) || t.Shape != nil && !matchesKey(t.Shape.Zero, v.Fields) {
			return nil, fmt.Errorf("ixgo2: invalid comparison layout")
		}
		t.KeyFields = v.Fields
		t.Key = k.BindKey(v.Fields)
	} else if len(v.Fields) != 0 {
		return nil, fmt.Errorf("ixgo2: unexpected comparison fields")
	}
	if v.Methods != nil {
		t.Methods = make(map[MethodKey]MethodImpl, len(v.Methods))
	}
	for _, m := range v.Methods {
		cl, err := p.imageClosure(m.Function)
		if err != nil {
			return nil, err
		}
		key := MethodKey{m.ID, m.Signature}
		impl, exists := t.Methods[key]
		if m.Direct {
			if m.Adapter != nil || !impl.acceptsPromotion(cl, v.Kind) {
				return nil, fmt.Errorf("ixgo2: invalid promoted method %s", m.ID)
			}
			impl.Promoted = cl
			t.Methods[key] = impl
			continue
		}
		if exists {
			return nil, fmt.Errorf("ixgo2: duplicate method %s", m.ID)
		}
		impl.Body = cl
		if m.Adapter != nil {
			if cl == nil || !m.Adapter.matches(m.ID, v.Kind, cl.Fn) {
				return nil, fmt.Errorf("ixgo2: invalid direct method %s", m.ID)
			}
			impl.Direct, err = m.Adapter.link(bindings)
			if err != nil {
				return nil, err
			}
		}
		t.Methods[key] = impl
	}
	return t, nil
}

// Check nested widths against the restored storage before binding any
// projections. Blank fields have storage but are never read by equality.
func matchesKey(r Fields, fields []KeyField) bool {
	if len(fields) != len(r) {
		return false
	}
	for i, f := range fields {
		data := r[i].X
		switch k := f.Kind; {
		case k == Void:
		case k == Structure:
			child, ok := data.(Fields)
			if !ok || !matchesKey(child, f.Fields) {
				return false
			}
		case k.IsArray():
			_, child, err := imageArrayKind(data, k)
			if err != nil || k.RecordArray() && k.ArrayLen() > 0 && !matchesKey(child, f.Fields) {
				return false
			}
		case data != nil:
			return false
		}
	}
	return true
}
