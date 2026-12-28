package engine

import (
	"fmt"
	"math"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/vm"
)

const imageBoxedFlag vm.Kind = 1 << 7

type ImageLiteral struct {
	Index   Reg
	Kind    vm.Kind
	Bool    bool
	Int     int
	Float   uint64
	Imag    uint64
	Text    string
	Closure int // one-based function index
	Bound   int
	Error   string
	Dynamic *ImageDynamic
	Method  *imageMethod
	Factory *ImageFactory
	Direct  *functionLayout
	Adapter *methodLayout
	Record  ImageRecord
	Select  *Selection
	Query   string
	Address *HostOrigin
	Reentry *ImageCallback
}

// Validate checks the same literal variant rules for linking and import
// inspection. Type assertions may pair a descriptor with scalar flags.
func (x *ImageLiteral) Validate() error {
	k, boxed := x.BoxedKind()
	if boxed && (!k.IsScalar() || k.IsComplex()) {
		return fmt.Errorf("ixgo2: invalid boxed literal")
	}
	refs := bytecode.Presence(boxed, x.Closure != 0, x.Bound != 0, x.Error != "",
		x.Dynamic != nil, x.Method != nil, x.Factory != nil, x.Direct != nil,
		x.Adapter != nil, x.Record != nil, x.Select != nil, x.Query != "",
		x.Address != nil, x.Reentry != nil)
	if refs&(refs-1) != 0 {
		return fmt.Errorf("ixgo2: ambiguous literal")
	}
	if x.Imag != 0 && x.Kind != vm.ComplexKind {
		return fmt.Errorf("ixgo2: imaginary part in non-complex literal")
	}
	if x.Select != nil {
		return x.Select.checkOpcodes()
	}
	if x.Reentry != nil && (x.Kind != 0 || x.Bool || x.Int != 0 || x.Float != 0 || x.Text != "") {
		return fmt.Errorf("ixgo2: invalid callback literal")
	}
	return nil
}

// BoxedKind identifies a built-in scalar stored in an interface literal.
func (x *ImageLiteral) BoxedKind() (Kind, bool) {
	return Kind(x.Kind &^ imageBoxedFlag), x.Kind&imageBoxedFlag != 0
}

// Slot returns the scalar fields before any object references are linked.
func (x *ImageLiteral) Slot() Slot {
	if k, boxed := x.BoxedKind(); boxed {
		switch {
		case k == Boolean:
			return vm.Boolean(x.Bool)
		case k.IsFloat():
			return vm.Number(math.Float64frombits(x.Float))
		case k == Text:
			return vm.Str(x.Text)
		}
	}
	switch x.Kind {
	case vm.BoolKind:
		return vm.Boolean(x.Bool)
	case vm.FloatKind:
		return vm.Number(math.Float64frombits(x.Float))
	case vm.TextKind:
		return vm.Str(x.Text)
	case vm.ComplexKind:
		return vm.Complex(complex(math.Float64frombits(x.Float), math.Float64frombits(x.Imag)))
	}
	v := vm.Tagged(x.Kind, nil)
	v.I = x.Int
	return v
}

// Optional function references are one-based. Zero denotes nil.
func (f *Function) imageID() int {
	if f == nil {
		return 0
	}
	return int(f.ID) + 1
}

func (p *Program) imageFunction(id int) *Function {
	if id <= 0 || id > len(p.code.Funcs) {
		return nil
	}
	return p.code.Funcs[id-1]
}

func (p *Program) imageTarget(cl *Closure) (int, error) {
	if cl == nil {
		return 0, nil
	}
	if cl.Fn == nil || cl.Fn.Module != p || len(cl.cells) != 0 {
		return 0, fmt.Errorf("ixgo2: cannot persist a live closure")
	}
	return cl.Fn.imageID(), nil
}

func (p *Program) imageClosure(id int) (*Closure, error) {
	if id == 0 {
		return nil, nil
	}
	if f := p.imageFunction(id); f != nil {
		return &Closure{Fn: f}, nil
	}
	return nil, fmt.Errorf("ixgo2: invalid function reference %d", id)
}

// Write directly into the batch allocated by Append. Bound types keep a
// shared ID, while private descriptors travel with the literal.
func (literal *ImageLiteral) save(f *Function, v *Literal, bound map[*DynamicType]bool) error {
	if o, ok := f.addresses[v.Index]; ok {
		*literal = ImageLiteral{Index: v.Index, Address: &o}
		return nil
	}
	x := v.Val
	if v.Boxed != Void {
		x = scalarSlot(reflect.ValueOf(x.X))
	}
	*literal = ImageLiteral{Index: v.Index, Kind: x.Kind()}
	if v.Boxed != Void {
		literal.Kind = imageBoxedFlag | vm.Kind(v.Boxed)
	}
	switch x.Kind() {
	case vm.BoolKind:
		literal.Bool = x.Bool()
		return nil
	case vm.FloatKind:
		literal.Float = math.Float64bits(x.Float())
		return nil
	case vm.TextKind:
		literal.Text = x.Text()
		return nil
	case vm.ComplexKind:
		z := x.Complex()
		literal.Float, literal.Imag = math.Float64bits(real(z)), math.Float64bits(imag(z))
		return nil
	}
	literal.Int = x.I
	if site, ok := x.X.(AssertionSite); ok {
		literal.Text, literal.Bool, x.X = site.From, site.Discard, site.Target
	}
	var err error
	switch obj := x.X.(type) {
	case nil:
	case *CallbackHost:
		literal.Reentry, err = obj.saveImage(f.Module)
	case NativeQuery:
		literal.Query, err = QueryName(obj)
	case *Selection:
		literal.Select, err = obj, obj.checkOpcodes()
	case *RecordShape:
		literal.Record, err = obj.SaveImage()
	case *DynamicType:
		if bound[obj] {
			literal.Bound = obj.ID
		} else {
			literal.Dynamic, err = obj.saveImage(f.Module)
		}
	case error:
		literal.Error, err = imageErrorName(obj)
	case *TableFactory:
		literal.Factory = obj.SaveImage()
	case *BoundFunc:
		literal.Direct = &obj.functionLayout
	case *BoundMethod:
		literal.Adapter = &obj.methodLayout
	case MethodSite:
		literal.Method = &imageMethod{ID: obj.Key.ID, Signature: obj.Key.Signature, Direct: obj.Direct}
		literal.Method.Function, err = f.Module.imageTarget(obj.Native)
	case *Closure:
		literal.Closure, err = f.Module.imageTarget(obj)
	default:
		err = fmt.Errorf("cannot save literal %T", obj)
	}
	return err
}

func (x *ImageLiteral) restore(f *Function, lit *Literal, link *imageLinker) error {
	if int(x.Index) >= f.Size {
		return fmt.Errorf("ixgo2: invalid literal")
	}
	if err := x.Validate(); err != nil {
		return err
	}
	val := x.Slot()
	var err error
	switch {
	case x.Reentry != nil:
		val.X, err = f.LoadCallback(x.Reentry, link.bindings)
	case x.Query != "":
		val.X, err = f.QueryTarget(x.Query)
	case x.Address != nil:
		val.X, err = x.Address.address(link.bindings)
		f.RecordAddress(x.Index, *x.Address)
	case x.Record != nil:
		val.X, err = x.Record.Restore()
	case x.Bound != 0:
		t := link.types[x.Bound]
		if t == nil {
			return fmt.Errorf("ixgo2: missing bound descriptor %d", x.Bound)
		}
		val.X = t
	case x.Dynamic != nil:
		val.X, err = x.Dynamic.Restore(link.p, link.bindings)
	case x.Error != "":
		val.X, err = imageErrorTarget(x.Error)
	case x.Factory != nil:
		val.X, err = x.Factory.Link(f, x.Index, link.bindings)
	case x.Direct != nil:
		val.X, err = x.Direct.link(f, x.Index, link.bindings)
	case x.Adapter != nil:
		val.X, err = x.Adapter.link(link.bindings)
	case x.Method != nil:
		m := x.Method
		if m.Adapter != nil {
			return fmt.Errorf("ixgo2: unexpected adapter for method lookup")
		}
		site := MethodSite{Direct: m.Direct, Key: MethodKey{m.ID, m.Signature}}
		site.Native, err = link.p.imageClosure(m.Function)
		val.X = site
	case x.Select != nil:
		val.X = x.Select
	case x.Closure != 0:
		val.X, err = link.p.imageClosure(x.Closure)
	}
	if err != nil {
		return err
	}
	if t, ok := val.X.(*DynamicType); ok && x.Text != "" {
		val.X = AssertionSite{Target: t, From: x.Text, Discard: x.Bool}
	}
	*lit = Literal{Index: x.Index, Val: val}
	if k, ok := x.BoxedKind(); ok {
		lit.Boxed = k
		lit.Val = Slot{X: Value{val, k}.underlyingValue()}
	}
	return nil
}

// Use standard-library identity, never the error message. An unrelated
// error with text "EOF" must not compare equal to io.EOF after loading.
func imageErrorName(err error) (string, error) {
	for name, v := range standardBindings {
		if e, ok := v.(LibraryError); ok && e.Err == err {
			return name, nil
		}
	}
	return "", fmt.Errorf("cannot save error %T", err)
}

func imageErrorTarget(name string) (any, error) {
	v, err := (HostOrigin{Name: name}).resolve(nil)
	if err != nil {
		return nil, err
	}
	e, ok := v.(LibraryError)
	if !ok {
		return nil, fmt.Errorf("ixgo2: invalid library error %q", name)
	}
	return e.Err, nil
}
