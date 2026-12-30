package engine

import (
	"cmp"
	"fmt"
	"go/constant"
	"go/token"
	"reflect"
	"slices"
	"sync/atomic"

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

// Exact values exist only in the host symbol table. An executable literal
// already carries its VM value and never needs the arbitrary-precision parser.
var decodeConstant atomic.Pointer[func(bytecode.Constant, string) (constant.Value, error)]

func EnableExactConstants() {
	if decodeConstant.Load() != nil {
		return
	}
	decode := bytecode.Constant.Decode
	decodeConstant.Store(&decode)
}

// Host declarations and reflected values share both type views and
// dispatch descriptors, even when only one of the two APIs is enabled.
type symbolWriter struct {
	*imageSymbols
	p     *Program
	bound map[*DynamicType]bool
	index map[Type]int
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
	// Grow preserves nil for empty tables. saveReceiver assigns view IDs in traversal order.
	v.Declarations = slices.Grow(v.Declarations, len(s.Declarations))
	for _, key := range hostabi.SortedNames(s.Declarations) {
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
	v.Aliases = slices.Grow(v.Aliases, len(s.Aliases))
	for _, name := range hostabi.SortedNames(s.Aliases) {
		v.Aliases = append(v.Aliases, [2]string{name, s.Aliases[name]})
	}
	return nil
}

func (link *imageLinker) canBind(desc *ImageDynamic) bool {
	return desc != nil && desc.ID > 0 && link.types[desc.ID] == nil
}

func (v *imageSymbols) restore(link *imageLinker) error {
	if v == nil {
		return nil
	}
	for _, desc := range v.Receivers {
		if !link.canBind(desc) {
			return fmt.Errorf("ixgo2: invalid type descriptor")
		}
		t, err := desc.Restore(link.p, link.bindings)
		if err != nil {
			return err
		}
		link.types[t.ID] = t
	}
	if err := link.restoreViews(v.Views); err != nil || v.ReflectionOnly {
		return err
	}
	s := link.p.code.Symbols
	decode := decodeConstant.Load()
	for _, d := range v.Declarations {
		if d.Type != nil {
			r, err := d.Type.restore(link)
			if err != nil {
				return err
			}
			s.Types[d.Key] = r
		}
		s.Declarations[d.Key] = d.Symbol
		if d.Symbol.Kind == token.CONST {
			if decode == nil {
				return fmt.Errorf("ixgo2: exported constant %q requires importing github.com/joeykchen/ixgo2/runtime/exactconst", d.Key)
			}
			val, err := (*decode)(d.Value, d.Key)
			if err != nil {
				return err
			}
			s.Constants[d.Key] = val
		}
	}
	for _, a := range v.Aliases {
		s.Aliases[a[0]] = a[1]
	}
	return nil
}

type imageReceiver struct {
	View            int
	Fields          []Kind
	Direct, Pointer int
}

func (v *symbolWriter) descriptor(t *DynamicType) error {
	if v.bound[t] {
		return nil
	}
	desc, err := t.saveImage(v.p)
	if err != nil {
		return err
	}
	v.Receivers = append(v.Receivers, desc)
	v.bound[t] = true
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

func (h *imageReceiver) restore(link *imageLinker) (ReceiverType, error) {
	if h.View < 0 || h.View >= len(link.views) {
		return ReceiverType{}, fmt.Errorf("ixgo2: invalid receiver view")
	}
	r := ReceiverType{View: link.views[h.View], Fields: h.Fields}
	if h.Direct == 0 && h.Pointer == 0 {
		return r, nil
	}
	r.Direct, r.Ptr = link.types[h.Direct], link.types[h.Pointer]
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
	Adapter    string
	Payload    bool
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
		if b.Adapter != nil {
			v.Adapter = b.Adapter.Key
			v.Payload = b.Adapter.Pack != nil
		}
		if t.Kind == Structure && !b.wrapped() {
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
			return cmp.Or(cmp.Compare(a.Function, b.Function), cmp.Compare(a.Index, b.Index))
		})
	}
	slices.SortFunc(out, func(a, b imageExport) int { return cmp.Compare(a.Type.ID, b.Type.ID) })
	return out, nil
}

func (link *imageLinker) linkExports(in []imageExport, opt LoadOptions) error {
	if len(in) == 0 {
		return nil
	}
	sites := resultSites{p: link.p}
	exports := NewNativeExports()
	link.p.code.Exports = exports
	types := hostabi.ResolveTypes(link.bindings, opt.ScalarType, opt.StructType)
	for _, v := range in {
		if !link.canBind(v.Type) || v.Type.Kind != Structure && !v.Type.Kind.IsScalar() {
			return fmt.Errorf("ixgo2: invalid binding for %s.%s", v.Path, v.Name)
		}
		desc, err := v.Type.Restore(link.p, link.bindings)
		if err != nil {
			return err
		}
		binding, err := v.resolve(types)
		if err != nil {
			return err
		}
		typ := binding.Typ
		if exports.Native[typ] != nil {
			return fmt.Errorf("ixgo2: duplicate binding for %s", typ)
		}
		link.types[v.Type.ID] = desc
		exports.Boxes[desc] = binding
		exports.Native[typ] = desc
		for _, site := range v.Sites {
			s, ok := sites.target(site, desc.Kind)
			if !ok || exports.Results[s] != nil {
				return fmt.Errorf("ixgo2: invalid result binding for %s", typ)
			}
			exports.Results[s] = binding
		}
	}
	return nil
}

// The same global can have multiple names. Match the complete (index,
// kind) pair from the restored name table, even when names share a slot.
type resultSites struct {
	p       *Program
	scanned int
	kinds   []uint32
}

func (r *resultSites) target(site imageSite, k Kind) (ResultSite, bool) {
	s := ResultSite{Index: site.Index}
	if site.Function != 0 {
		s.Fn = r.p.imageFunction(site.Function)
		return s, s.Fn != nil && s.Index >= 0 && s.Index < len(s.Fn.Results) && s.Fn.Results[s.Index] == k
	}
	c := &r.p.code
	if s.Index < 0 || s.Index >= c.GlobalCount {
		return s, false
	}
	// Scalar kinds fit in one word per slot. Scan a handful of times
	// first, or longer if a sparse index would cost more than the scans.
	bit := uint32(1) << k
	if bit == 0 || r.scanned < max(4*len(c.Globals), c.GlobalCount) {
		r.scanned += len(c.Globals)
		for _, v := range c.Globals {
			if int(v.Index) == s.Index && v.Kind == k {
				return s, true
			}
		}
		return s, false
	}
	if r.kinds == nil {
		r.kinds = make([]uint32, c.GlobalCount)
		for _, v := range c.Globals {
			r.kinds[v.Index] |= 1 << v.Kind
		}
	}
	return s, r.kinds[s.Index]&bit != 0
}

// Only interface boxes can cross the host boundary as named records.
// Field kinds come from the validated comparison layout, shared with
// equality. The resolver must supply the same field names and tags.
func (v imageExport) resolve(resolve hostabi.BindingTypes) (*NativeBinding, error) {
	var w *hostabi.ValueType
	if v.Adapter != "" {
		w = resolve.Values[v.Adapter]
		if w == nil || w.Validate(v.Adapter) != nil || w.Type.PkgPath() != v.Path || w.Type.Name() != v.Name || v.Type.Kind != Structure || (w.Pack != nil) != v.Payload {
			return nil, fmt.Errorf("ixgo2: missing or incompatible value adapter %q", v.Adapter)
		}
	} else if v.Payload {
		return nil, fmt.Errorf("ixgo2: missing payload adapter")
	}
	var fields []reflect.StructField
	if v.Type.Kind == Structure {
		if !v.Type.Comparable || v.Type.Native || len(v.Sites) != 0 {
			return nil, fmt.Errorf("ixgo2: invalid bound record")
		}
		if w != nil && !w.Record {
			if len(v.Fields) != 0 || len(v.Type.Fields) != 1 || v.Type.Fields[0].Kind != AnyKind {
				return nil, fmt.Errorf("ixgo2: invalid wrapped type %s", v.Adapter)
			}
			return &NativeBinding{Typ: w.Type, Adapter: w}, nil
		}
		if len(v.Fields) != len(v.Type.Fields) || w == nil && v.Type.Methods != nil && resolve.Named[v.Path+"."+v.Name] == nil {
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
	if w != nil {
		if !w.Matches(fields) {
			return nil, fmt.Errorf("ixgo2: incompatible record %s", v.Adapter)
		}
		return &NativeBinding{Typ: w.Type, Adapter: w}, nil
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
