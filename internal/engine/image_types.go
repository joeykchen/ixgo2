package engine

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

type ImageView struct {
	Adapter               *imageReflection
	Name, Path, Display   string
	Kind                  reflect.Kind
	Native, NonComparable bool
	ID                    int
	FieldValues           bool
	Fields                []imageField
	Element               int
	Indirect              bool
	Length                int
	MapKey                reflect.Kind
	ChanDir               reflect.ChanDir
}

type imageField struct {
	Name, Path string
	Tag        reflect.StructTag
	Offset     uintptr
	Anonymous  bool
	Type       int
}

// Keep field types before their enclosing struct. Only an element
// edge to a script type may point forward, closing a recursive graph.
func (v *symbolWriter) saveView(t Type) int {
	var pending []Type
	id := v.saveViewTree(t, &pending)
	for i := 0; i < len(pending); i++ {
		parent := pending[i]
		child := v.saveViewTree(reflectx.Elem(parent), &pending)
		if child < 0 {
			return -1
		}
		v.Views[v.index[parent]].Element = child + 1
	}
	return id
}

// Keep the usual children-first order for acyclic views. A field that
// meets an active ancestor must be retried after its enclosing element
// gets an index, so discard the partial record as we unwind.
func (v *symbolWriter) saveViewTree(t Type, pending *[]Type) int {
	if id, ok := v.index[t]; ok {
		return id
	}
	v.index[t] = -1
	item := ImageView{Name: t.Name(), Path: t.PkgPath(), Display: t.String(), NonComparable: !t.Comparable()}
	var elem Type
	switch s := t.(type) {
	case *reflectx.ScriptType:
		item.Kind, elem = s.ReflectKind, s.Elem
		for i := range s.Fields {
			if v.saveViewTree(s.Fields[i].View, pending) < 0 {
				delete(v.index, t)
				return -1
			}
		}
		// Only materialize completed records. Empty tables must stay nil.
		if n := len(s.Fields); n != 0 {
			item.Fields = make([]imageField, n)
			for i := range s.Fields {
				f := &s.Fields[i]
				item.Fields[i] = imageField{f.Name, f.PkgPath, f.Tag, f.Offset, f.Anonymous, v.index[f.View]}
			}
		}
	case reflectx.Indirect:
		item.Kind, item.Indirect, elem = s.Kind(), true, s.Elem
	case reflect.Type:
		item.Kind, item.Native = s.Kind(), true
		switch item.Kind {
		case reflect.Array:
			item.Length, elem = s.Len(), s.Elem()
		case reflect.Map:
			item.MapKey, elem = s.Key().Kind(), s.Elem()
		case reflect.Pointer, reflect.Slice, reflect.Chan:
			if s.Name() != "" {
				return -1
			}
			if item.Kind == reflect.Chan {
				item.ChanDir, item.Display = s.ChanDir(), ""
			}
			elem = s.Elem()
		default:
			if nativeView(item.Kind) != s {
				return -1
			}
		}
	default:
		return -1
	}
	if elem != nil {
		item.Element = v.saveViewTree(elem, pending) + 1
		if item.Element == 0 {
			if _, ok := elem.(*reflectx.ScriptType); !ok {
				delete(v.index, t)
				return -1
			}
			*pending = append(*pending, t)
		}
	}
	id := len(v.Views)
	v.index[t] = id
	v.Views = append(v.Views, item)
	return id
}

func nativeView(r reflect.Kind) reflect.Type {
	if r == reflect.Interface {
		return reflect.TypeFor[any]()
	}
	if r >= reflect.Bool && r <= reflect.Complex128 || r == reflect.String {
		return scalarViews[scalarKinds[r]]
	}
	return nil
}

func (link *imageLinker) restoreViews(items []ImageView) error {
	link.views = make([]Type, len(items))
	// Allocate identities before connecting an element to a later view.
	for id := range items {
		it := &items[id]
		if !it.Native && !it.Indirect {
			link.views[id] = &reflectx.ScriptType{}
		}
	}
	for id := range items {
		it := &items[id]
		desc := link.types[it.ID]
		t, err := it.restore(link.views, id, desc)
		if err != nil {
			return err
		}
		if it.ID != 0 {
			if err := it.link(link.p, t, desc); err != nil {
				return err
			}
		}
		link.views[id] = t
	}
	return nil
}

func (v *ImageView) restore(views []Type, id int, desc *DynamicType) (Type, error) {
	if err := v.validateMetadata(); err != nil {
		return nil, err
	}
	elem, err := v.element(views)
	if err != nil {
		return nil, err
	}
	if v.Indirect || v.Native && elem != nil {
		return v.restoreIndirect(elem, desc)
	}
	if v.Native {
		t := nativeView(v.Kind)
		if t == nil {
			return nil, fmt.Errorf("ixgo2: invalid native type %s", v.Name)
		}
		return t, nil
	}
	t := views[id].(*reflectx.ScriptType)
	*t = reflectx.ScriptType{Display: v.Display, TypeName: v.Name, Path: v.Path, ReflectKind: v.Kind, Elem: elem, IsComparable: !v.NonComparable}
	if v.Kind == reflect.Struct {
		t.Fields = make([]reflectx.Field, len(v.Fields))
		for j, f := range v.Fields {
			if f.Type < 0 || f.Type >= id {
				return nil, fmt.Errorf("ixgo2: invalid field type %q", f.Name)
			}
			t.Fields[j] = reflectx.Field{StructField: reflect.StructField{Name: f.Name, PkgPath: f.Path, Tag: f.Tag, Offset: f.Offset, Anonymous: f.Anonymous}, View: views[f.Type]}
		}
	}
	return t, nil
}

func (v *ImageView) restoreIndirect(elem Type, desc *DynamicType) (Type, error) {
	e, native := elem.(reflect.Type)
	if elem == nil || native != v.Native || v.Native == v.Indirect {
		return nil, fmt.Errorf("ixgo2: invalid indirect view")
	}
	switch v.Kind {
	case reflect.Array:
		if !native || v.Length < 0 || int64(v.Length) > ArrayLimit(e.Kind() == reflect.Uint8) || e.Size() > 0 && uintptr(v.Length) > ^uintptr(0)/e.Size() {
			return nil, fmt.Errorf("ixgo2: invalid reflected array length")
		}
		t := reflect.ArrayOf(v.Length, e)
		if t.String() != v.Display {
			return nil, fmt.Errorf("ixgo2: invalid reflected array type")
		}
		return t, nil
	case reflect.Chan, reflect.Map:
		if !native || !hostabi.SharedValue(e) {
			return nil, fmt.Errorf("ixgo2: invalid %s element", v.Kind)
		}
		if v.Kind == reflect.Chan {
			if !slices.Contains(ChannelDirs[:], v.ChanDir) {
				return nil, fmt.Errorf("ixgo2: invalid channel direction")
			}
			ch := reflect.ChanOf(v.ChanDir, e)
			if v.ID != 0 && (desc == nil || !desc.Native || !desc.Kind.IsChannel() || desc.Kind.NativeType() != ch) {
				return nil, fmt.Errorf("ixgo2: invalid reflected channel %d", v.ID)
			}
			return ch, nil
		}
		key := nativeView(v.MapKey)
		if key == nil || !hostabi.Shared(key) {
			return nil, fmt.Errorf("ixgo2: invalid map type")
		}
		return reflect.MapOf(key, e), nil
	case reflect.Slice:
		return SliceViewOf(elem), nil
	case reflect.Pointer:
		return PointerViewOf(elem), nil
	default:
		return nil, fmt.Errorf("ixgo2: invalid indirect kind")
	}
}

func (v ImageView) element(views []Type) (Type, error) {
	if v.Element == 0 {
		return nil, nil
	}
	if v.Element < 1 || v.Element > len(views) || views[v.Element-1] == nil {
		return nil, fmt.Errorf("ixgo2: invalid element %d", v.Element)
	}
	return views[v.Element-1], nil
}

func (v ImageView) validateMetadata() error {
	if v.ChanDir != 0 && (v.Kind != reflect.Chan || !v.Native) {
		return fmt.Errorf("ixgo2: unexpected channel direction")
	}
	if v.MapKey != 0 && (v.Kind != reflect.Map || !v.Native) {
		return fmt.Errorf("ixgo2: unexpected map key")
	}
	if v.Length != 0 && (v.Kind != reflect.Array || !v.Native) {
		return fmt.Errorf("ixgo2: unexpected array length")
	}
	return nil
}

func (v *symbolWriter) saveReflection() error {
	types := make([]*DynamicType, 0, len(v.p.code.Reflected))
	for _, t := range v.p.code.Reflected {
		types = append(types, t)
	}
	slices.SortFunc(types, func(a, b *DynamicType) int { return cmp.Compare(a.ID, b.ID) })
	// These are lower bounds. Fields can introduce more views, and
	// native exports may already have supplied some descriptors.
	v.Views = slices.Grow(v.Views, len(types))
	v.Receivers = slices.Grow(v.Receivers, max(0, len(types)-len(v.bound)))
	for _, t := range types {
		id := v.saveView(t.View)
		if id < 0 {
			return fmt.Errorf("ixgo2: unsupported reflected type %s", t.Name)
		}
		if err := v.descriptor(t); err != nil {
			return err
		}
		for j, f := range t.Fields {
			typ, ok := reflectx.FieldType(t.View, j)
			if !ok || v.p.code.Reflected[typ] != f {
				return fmt.Errorf("ixgo2: missing field descriptor for %s", t.Name)
			}
		}
		a, err := v.saveAdapters(t)
		if err != nil {
			return err
		}
		v.Views[id].Adapter = a
		v.Views[id].ID = t.ID
		v.Views[id].FieldValues = len(t.Fields) > 0
	}
	return nil
}

// Field views have already been linked. Their descriptors are the same
// ones used for boxing and assertions in ordinary script code.
func (v *ImageView) link(p *Program, view Type, t *DynamicType) error {
	if t == nil || p.code.Reflected[view] != nil || t.hasView() {
		return fmt.Errorf("ixgo2: invalid reflected type %d", v.ID)
	}
	if p.code.Reflected == nil {
		p.code.Reflected = make(map[Type]*DynamicType)
	}
	if t.ReflectInfo == nil {
		t.ReflectInfo = &ReflectInfo{}
	}
	t.View = view
	p.code.Reflected[view] = t
	if v.FieldValues {
		if t.Kind != Structure || t.Shape == nil || len(t.Shape.Zero) != len(v.Fields) {
			return fmt.Errorf("ixgo2: invalid reflected fields for %s", t.Name)
		}
		// Only script structs restore fields. Validate before allocating.
		st, ok := view.(*reflectx.ScriptType)
		for j := range v.Fields {
			if !ok || j >= len(st.Fields) || p.code.Reflected[st.Fields[j].View] == nil {
				return fmt.Errorf("ixgo2: invalid reflected field %d", j)
			}
		}
		t.Fields = slices.Grow(t.Fields, len(v.Fields))
		for j := range v.Fields {
			t.Fields = append(t.Fields, p.code.Reflected[st.Fields[j].View])
		}
	}
	return nil
}
