package engine

import (
	"cmp"
	"fmt"
	"go/constant"
	"go/token"
	"maps"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

type imageSymbols struct {
	Views          []ImageView
	ReflectionOnly bool
	Declarations   []imageDecl
	Aliases        [][2]string
	Receivers      []*ImageDynamic
}

type imageDecl struct {
	Type   *imageReceiver
	Key    string
	Symbol Symbol
	Value  bytecode.Constant
}

func (v *symbolWriter) save() error {
	if err := v.saveReflection(); err != nil {
		return err
	}
	s := v.p.code.Symbols
	if s == nil {
		return nil
	}
	if len(s.Externals) != 0 {
		return fmt.Errorf("ixgo2: cannot persist external symbols")
	}
	for _, key := range slices.Sorted(maps.Keys(s.Declarations)) {
		d := imageDecl{Key: key, Symbol: s.Declarations[key]}
		if value := s.Constants[key]; value != nil {
			d.Value = bytecode.EncodeConstant(value)
		}
		if r, ok := s.Types[key]; ok {
			var err error
			if d.Type, err = v.saveReceiver(r); err != nil {
				return err
			}
		}
		v.Declarations = append(v.Declarations, d)
	}
	for _, name := range slices.Sorted(maps.Keys(s.Aliases)) {
		v.Aliases = append(v.Aliases, [2]string{name, s.Aliases[name]})
	}
	return nil
}

func (v *imageSymbols) restore(p *Program, bound map[int]*DynamicType, bindings Bindings) ([]Type, error) {
	for _, desc := range v.Receivers {
		if desc == nil || desc.ID <= 0 || bound[desc.ID] != nil {
			return nil, fmt.Errorf("ixgo2: invalid type descriptor")
		}
		t, err := desc.Restore(p, bindings)
		if err != nil {
			return nil, err
		}
		bound[t.ID] = t
	}
	views := make([]Type, len(v.Views))
	// Allocate identities before connecting an element to a later view.
	for id, it := range v.Views {
		if !it.Native && !it.Indirect {
			views[id] = &reflectx.ScriptType{}
		}
	}
	for id, it := range v.Views {
		desc := bound[it.ID]
		t, err := it.restore(views, id, desc)
		if err != nil {
			return nil, err
		}
		if it.ID != 0 {
			if err := it.link(p, t, desc); err != nil {
				return nil, err
			}
		}
		views[id] = t
	}
	if v.ReflectionOnly {
		return views, nil
	}
	s := p.code.Symbols
	s.Declarations = map[string]Symbol{}
	s.Constants = map[string]constant.Value{}
	s.Aliases = map[string]string{}
	s.Types = map[string]ReceiverType{}
	for _, d := range v.Declarations {
		if d.Type != nil {
			r, err := d.Type.restore(views, bound)
			if err != nil {
				return nil, err
			}
			s.Types[d.Key] = r
		}
		s.Declarations[d.Key] = d.Symbol
		if d.Symbol.Kind == token.CONST {
			val, err := d.Value.Decode(d.Key)
			if err != nil {
				return nil, err
			}
			s.Constants[d.Key] = val
		}
	}
	for _, a := range v.Aliases {
		s.Aliases[a[0]] = a[1]
	}
	return views, nil
}

type imageReceiver struct {
	View            int
	Fields          []Kind
	Direct, Pointer int
}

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
		for _, f := range s.Fields {
			id := v.saveViewTree(f.View, pending)
			if id < 0 {
				delete(v.index, t)
				return -1
			}
			item.Fields = append(item.Fields, imageField{f.Name, f.PkgPath, f.Tag, f.Offset, f.Anonymous, id})
		}
	case reflectx.Indirect:
		item.Kind, item.Indirect, elem = s.Kind(), true, s.Elem
	case reflect.Type:
		item.Kind, item.Native = s.Kind(), true
		if item.Kind == reflect.Array {
			item.Length = s.Len()
			elem = s.Elem()
		} else if item.Kind == reflect.Map {
			item.MapKey = s.Key().Kind()
			elem = s.Elem()
		} else if item.Kind == reflect.Pointer || item.Kind == reflect.Slice || item.Kind == reflect.Chan {
			if s.Name() != "" {
				return -1
			}
			if item.Kind == reflect.Chan {
				item.ChanDir, item.Display = s.ChanDir(), ""
			}
			elem = s.Elem()
		} else if nativeView(item.Kind) != s {
			return -1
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
		return storedArrays[r].elem
	}
	return nil
}

func (v ImageView) restore(views []Type, id int, desc *DynamicType) (Type, error) {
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

func (v ImageView) restoreIndirect(elem Type, desc *DynamicType) (Type, error) {
	_, native := elem.(reflect.Type)
	if elem == nil || native != v.Native || v.Native == v.Indirect {
		return nil, fmt.Errorf("ixgo2: invalid indirect view")
	}
	switch v.Kind {
	case reflect.Array:
		e, ok := elem.(reflect.Type)
		if !ok || v.Length < 0 || v.Length >= int(arrayBase) || v.Length > SliceLimit(e.Kind() == reflect.Uint8) || e.Size() > 0 && uintptr(v.Length) > ^uintptr(0)/e.Size() {
			return nil, fmt.Errorf("ixgo2: invalid reflected array length")
		}
		t := reflect.ArrayOf(v.Length, e)
		if t.String() != v.Display {
			return nil, fmt.Errorf("ixgo2: invalid reflected array type")
		}
		return t, nil
	case reflect.Chan, reflect.Map:
		e, ok := elem.(reflect.Type)
		if !ok || !(hostabi.Shared(e) || e == reflect.TypeFor[any]()) {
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

func (v *symbolWriter) saveReceiver(r ReceiverType) (*imageReceiver, error) {
	h := &imageReceiver{View: v.saveView(r.View), Fields: r.Fields}
	if h.View < 0 {
		return nil, fmt.Errorf("ixgo2: cannot save receiver view %s", r.View)
	}
	if r.Direct != nil {
		h.Direct, h.Pointer = r.Direct.ID, r.Ptr.ID
		for _, t := range []*DynamicType{r.Direct, r.Ptr} {
			if err := v.descriptor(t); err != nil {
				return nil, err
			}
		}
	}
	return h, nil
}

func (h *imageReceiver) restore(views []Type, bound map[int]*DynamicType) (ReceiverType, error) {
	if h.View < 0 || h.View >= len(views) {
		return ReceiverType{}, fmt.Errorf("ixgo2: invalid receiver view")
	}
	r := ReceiverType{View: views[h.View], Fields: h.Fields}
	if h.Direct == 0 && h.Pointer == 0 {
		return r, nil
	}
	r.Direct, r.Ptr = bound[h.Direct], bound[h.Pointer]
	if r.Direct == nil || r.Ptr == nil || !r.Ptr.Kind.IsAddress() {
		return ReceiverType{}, fmt.Errorf("ixgo2: invalid receiver binding")
	}
	if r.Direct.Kind == Structure {
		v, ok := r.View.(*reflectx.ScriptType)
		if !ok || v.ReflectKind != reflect.Struct || len(v.Fields) != len(r.Fields) || r.Direct.Shape == nil || len(r.Direct.Shape.Zero) != len(r.Fields) {
			return ReceiverType{}, fmt.Errorf("ixgo2: invalid structure layout")
		}
		for i, k := range r.Fields {
			if !matchesReceiverField(v.Fields[i].View, k) {
				return ReceiverType{}, fmt.Errorf("ixgo2: invalid field %q", v.Fields[i].Name)
			}
		}
	} else if !matchesReceiverField(r.View, r.Direct.Kind) || len(r.Fields) != 0 {
		return ReceiverType{}, fmt.Errorf("ixgo2: invalid scalar layout")
	}
	return r, nil
}

func matchesReceiverField(t Type, k Kind) bool {
	v, ok := t.(interface{ Kind() reflect.Kind })
	if !ok {
		return false
	}
	if k == EmptyRecord {
		return v.Kind() == reflect.Struct && reflectx.NumField(t) == 0
	}
	return k.IsScalar() && v.Kind() == k.NativeType().Kind()
}

type imageNativeField struct {
	Name string
	Tag  reflect.StructTag
}
type imageExport struct {
	Fields     []imageNativeField
	Path, Name string
	Type       *ImageDynamic
	Sites      []imageSite
}

type imageSite struct {
	Function int // One based. Zero denotes a global.
	Index    int
}

func (p *Program) saveExports(bound map[*DynamicType]bool) ([]imageExport, error) {
	out := make([]imageExport, 0, len(p.code.Exports.Boxes))
	index := make(map[*NativeBinding]int, len(p.code.Exports.Boxes))
	for t, b := range p.code.Exports.Boxes {
		bound[t] = true
		if t.Kind != Structure && !t.Kind.IsScalar() {
			return nil, fmt.Errorf("ixgo2: cannot persist %v binding", b.Typ)
		}
		d, err := t.saveImage(p)
		if err != nil {
			return nil, err
		}
		v := imageExport{Path: b.Typ.PkgPath(), Name: b.Typ.Name(), Type: d}
		if t.Kind == Structure {
			for i := range b.Typ.NumField() {
				f := b.Typ.Field(i)
				v.Fields = append(v.Fields, imageNativeField{f.Name, f.Tag})
			}
		}
		index[b] = len(out)
		out = append(out, v)
	}
	for k, binding := range p.code.Exports.Results {
		i, ok := index[binding]
		if !ok {
			return nil, fmt.Errorf("ixgo2: missing type for exported result")
		}
		site := imageSite{Function: k.Fn.imageID(), Index: k.Index}
		out[i].Sites = append(out[i].Sites, site)
	}
	for _, v := range out {
		slices.SortFunc(v.Sites, func(a, b imageSite) int {
			if n := cmp.Compare(a.Function, b.Function); n != 0 {
				return n
			}
			return cmp.Compare(a.Index, b.Index)
		})
	}
	slices.SortFunc(out, func(a, b imageExport) int { return cmp.Compare(a.Type.ID, b.Type.ID) })
	return out, nil
}

func (p *Program) linkExports(in []imageExport, opt LoadOptions, byID map[int]*DynamicType, bindings Bindings) error {
	if len(in) == 0 {
		return nil
	}
	p.code.Exports = NewNativeExports()
	types := hostabi.ResolveTypes(bindings, opt.ScalarType, opt.StructType)
	for _, v := range in {
		if v.Type == nil || v.Type.ID <= 0 || byID[v.Type.ID] != nil || v.Type.Kind != Structure && !v.Type.Kind.IsScalar() {
			return fmt.Errorf("ixgo2: invalid binding for %s.%s", v.Path, v.Name)
		}
		desc, err := v.Type.Restore(p, bindings)
		if err != nil {
			return err
		}
		binding, err := v.resolve(types)
		if err != nil {
			return err
		}
		typ := binding.Typ
		if p.code.Exports.Native[typ] != nil {
			return fmt.Errorf("ixgo2: duplicate binding for %s", typ)
		}
		byID[v.Type.ID] = desc
		p.code.Exports.Boxes[desc] = binding
		p.code.Exports.Native[typ] = desc
		for _, site := range v.Sites {
			s, ok := site.target(p, desc.Kind)
			if !ok || p.code.Exports.Results[s] != nil {
				return fmt.Errorf("ixgo2: invalid result binding for %s", typ)
			}
			p.code.Exports.Results[s] = binding
		}
	}
	return nil
}

func (site imageSite) target(p *Program, k Kind) (ResultSite, bool) {
	s := ResultSite{Index: site.Index}
	if site.Function == 0 {
		for _, v := range p.code.Globals {
			if int(v.Index) == s.Index && v.Kind == k {
				return s, true
			}
		}
		return s, false
	}
	s.Fn = p.imageFunction(site.Function)
	return s, s.Fn != nil && s.Index >= 0 && s.Index < len(s.Fn.Results) && s.Fn.Results[s.Index] == k
}

// Only interface boxes can cross the host boundary as named records.
// Field kinds come from the validated comparison layout, shared with
// equality. The resolver must supply the same field names and tags.
func (v imageExport) resolve(resolve hostabi.BindingTypes) (*NativeBinding, error) {
	var fields []reflect.StructField
	if v.Type.Kind == Structure {
		if len(v.Fields) != len(v.Type.Fields) || !v.Type.Comparable || v.Type.Native || len(v.Type.Methods) != 0 && resolve.Named[v.Path+"."+v.Name] == nil || len(v.Sites) != 0 {
			return nil, fmt.Errorf("ixgo2: invalid bound record")
		}
		fields = make([]reflect.StructField, len(v.Fields))
		for j, f := range v.Fields {
			k := v.Type.Fields[j].Kind
			if !token.IsIdentifier(f.Name) || !token.IsExported(f.Name) || !k.IsScalar() {
				return nil, fmt.Errorf("ixgo2: invalid bound field %q", f.Name)
			}
			fields[j] = NativeField(f.Name, f.Tag, k)
		}
	} else if len(v.Fields) != 0 {
		return nil, fmt.Errorf("ixgo2: unexpected binding fields")
	}
	typ, err := resolve.Resolve(v.Path, v.Name, v.Type.Kind.NativeType(), fields)
	if err != nil {
		return nil, err
	}
	if typ == nil {
		return nil, fmt.Errorf("ixgo2: missing type binding %s.%s", v.Path, v.Name)
	}
	return &NativeBinding{Typ: typ}, nil
}
