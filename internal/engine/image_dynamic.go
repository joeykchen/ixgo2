package engine

import (
	"cmp"
	"fmt"
	"go/token"
	"maps"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/reflectx"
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

func (t *DynamicType) saveImage(p *Program) (*ImageDynamic, error) {
	if t == nil || t.ReflectInfo != nil && t.View != nil && p.code.Reflected[t.View] != t {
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
		if n := cmp.Compare(a.ID, b.ID); n != 0 {
			return n
		}
		return cmp.Compare(a.Signature, b.Signature)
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

func (v *ImageDynamic) nativeMap() bool { return v != nil && v.Native && v.Kind.IsMap() }

func (v *ImageDynamic) Restore(p *Program, bindings Bindings) (*DynamicType, error) {
	if v.nativeMap() && !v.Kind.ScalarMap() {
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
	if len(v.Methods) > 0 {
		t.Methods = make(map[MethodKey]MethodImpl)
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

// Host declarations and reflected values share both type views and
// dispatch descriptors, even when only one of the two APIs is enabled.
type symbolWriter struct {
	*imageSymbols
	p     *Program
	bound map[*DynamicType]bool
	index map[Type]int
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

func (v *symbolWriter) saveReflection() error {
	types := slices.SortedFunc(maps.Values(v.p.code.Reflected), func(a, b *DynamicType) int { return cmp.Compare(a.ID, b.ID) })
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
func (v ImageView) link(p *Program, view Type, t *DynamicType) error {
	if t == nil || p.code.Reflected[view] != nil || t.ReflectInfo != nil && t.View != nil {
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
		for j := range v.Fields {
			typ, ok := reflectx.FieldType(view, j)
			if !ok || p.code.Reflected[typ] == nil {
				return fmt.Errorf("ixgo2: invalid reflected field %d", j)
			}
			t.Fields = append(t.Fields, p.code.Reflected[typ])
		}
	}
	return nil
}

type imageReflection struct {
	Elem, Key int
	Methods   []imageReflectedMethod
	Signature *imageSignature
}

type imageSignature struct {
	In, Out                   []int
	Variadic, Invoke, Factory int
}

func (s *ReflectSignature) image() *imageSignature {
	ids := make([]int, len(s.In)+len(s.Out))
	save := func(tuple []*DynamicType) []int {
		if len(tuple) == 0 {
			return nil
		}
		dst := takeWindow(&ids, len(tuple))
		for i, t := range tuple {
			dst[i] = t.ID
		}
		return dst
	}
	v := &imageSignature{In: save(s.In), Out: save(s.Out), Invoke: s.invoke.imageID(), Factory: s.factory.imageID()}
	if s.Variadic != nil {
		v.Variadic = s.Variadic.ID
	}
	return v
}

type imageReflectedMethod struct {
	Name, Path, Identity                             string
	Abstract, Signature, Expression, Wrapper, Target int
}

func (v *symbolWriter) saveAdapters(t *DynamicType) (*imageReflection, error) {
	var a imageReflection
	if t.Signature != nil {
		a.Signature = t.Signature.image()
	}
	if t.Elem != nil {
		a.Elem = t.Elem.ID
	}
	if t.MapKey != nil {
		a.Key = t.MapKey.ID
	}
	for _, m := range t.Listed {
		if m.Abstract == nil && m.Signature == nil {
			continue
		}
		item := imageReflectedMethod{Name: m.Name, Path: m.Path}
		if m.Abstract != nil {
			item.Abstract = v.saveView(m.Abstract) + 1
			if item.Abstract == 0 {
				return nil, fmt.Errorf("ixgo2: unsupported abstract method %s", m.Name)
			}
		} else {
			if m.Expr == nil || m.Wrapper == nil || m.Target == nil {
				return nil, fmt.Errorf("ixgo2: incomplete method %s", m.Name)
			}
			item.Signature, item.Expression = m.Signature.ID, m.Expr.ID
			item.Target, item.Wrapper = m.Target.imageID(), m.Wrapper.imageID()
			if v.p.code.Symbols != nil {
				item.Identity = v.p.code.Symbols.Methods[m.Wrapper]
			}
		}
		a.Methods = append(a.Methods, item)
	}
	if a.Signature == nil && a.Elem == 0 && a.Key == 0 && len(a.Methods) == 0 {
		return nil, nil
	}
	return &a, nil
}

// Callback identities and captures are available only after linking all
// function bodies. No reflected code runs while the module is loading.
func (v *imageSymbols) linkAdapters(p *Program, bound map[int]*DynamicType, views []Type) error {
	for _, item := range v.Views {
		a := item.Adapter
		if a == nil {
			continue
		}
		t := bound[item.ID]
		if !t.hasView() {
			return fmt.Errorf("ixgo2: missing reflected type %d", item.ID)
		}
		if a.Elem != 0 {
			if item.Element == 0 || v.Views[item.Element-1].ID != a.Elem || !bound[a.Elem].hasView() ||
				!(item.Kind == reflect.Pointer && t.Kind == PointerKind || item.Kind == reflect.Array && t.Kind.IsArray() ||
					item.Kind == reflect.Slice && t.Kind.IsSlice() || item.Kind == reflect.Map && t.Kind.IsMap() ||
					item.Kind == reflect.Chan && t.Kind.IsChannel()) {
				return fmt.Errorf("ixgo2: invalid element descriptor for %s", t.Name)
			}
			t.Elem = bound[a.Elem]
		}
		if a.Key != 0 {
			key := bound[a.Key]
			if !t.Kind.IsMap() || t.Elem == nil || !key.hasView() || !key.View.Comparable() ||
				(key.Kind != t.Kind.key() && !(key.Kind.IsArray() && t.Kind.key() == ArrayKind)) {
				return fmt.Errorf("ixgo2: invalid map key for %s", t.Name)
			}
			t.MapKey = key
		}
		if sig := a.Signature; sig != nil {
			if t.Kind != Callable || !functionView(t.View) || !sig.link(p, bound, t) {
				return fmt.Errorf("ixgo2: invalid reflection signature for %s", t.Name)
			}
		}
		for _, m := range a.Methods {
			x, ok := m.resolve(p, t, bound, views)
			if !ok {
				return fmt.Errorf("ixgo2: invalid reflected method %s.%s", t.Name, m.Name)
			}
			t.Listed = append(t.Listed, x)
		}
	}
	return nil
}

func (m imageReflectedMethod) resolve(p *Program, t *DynamicType, bound map[int]*DynamicType, views []Type) (ReflectedMethod, bool) {
	x := ReflectedMethod{Name: m.Name, Path: m.Path}
	if m.Abstract != 0 {
		if !t.Kind.IsInterface() || m.Abstract < 1 || m.Abstract > len(views) || m.Wrapper != 0 || m.Target != 0 || m.Signature != 0 || m.Expression != 0 {
			return x, false
		}
		x.Abstract = views[m.Abstract-1]
		return x, functionView(x.Abstract)
	}
	x.Wrapper, x.Target = p.imageFunction(m.Wrapper), p.imageFunction(m.Target)
	x.Signature, x.Expr = bound[m.Signature], bound[m.Expression]
	if !token.IsExported(m.Name) || !matchesMethod(x.Wrapper, x.Signature) || !matchesMethod(x.Target, x.Expr) {
		return x, false
	}
	if x.Wrapper.Name != m.Name || !x.Wrapper.MethodWrap || len(x.Wrapper.Captures) != 1 {
		return x, false
	}
	if p.code.Symbols != nil {
		p.code.Symbols.Methods[x.Wrapper] = m.Identity
	}
	return x, true
}

func functionView(t Type) bool {
	v, ok := t.(*reflectx.ScriptType)
	return ok && v.ReflectKind == reflect.Func
}

func matchesMethod(f *Function, t *DynamicType) bool {
	return f != nil && t.hasView() && t.Kind == Callable && functionView(t.View) && f.SignatureID == t.ID
}

// All type views and function bodies are present by this point. Each
// adapter belongs to exactly one signature and carries no operation data.
func (v *imageSignature) link(p *Program, bound map[int]*DynamicType, t *DynamicType) bool {
	n, m := len(v.In), len(v.Out)
	types := make([]*DynamicType, n+m)
	s := &ReflectSignature{In: types[:n:n], Out: types[n:]}
	resolve := func(dst []*DynamicType, ids []int) bool {
		for i, id := range ids {
			dst[i] = bound[id]
			if !dst[i].hasView() {
				return false
			}
		}
		return true
	}
	if !resolve(s.In, v.In) || !resolve(s.Out, v.Out) {
		return false
	}
	if v.Variadic != 0 {
		s.Variadic = bound[v.Variadic]
		if n == 0 || !s.In[n-1].variadicSliceOf(s.Variadic) {
			return false
		}
	}
	if v.Invoke != 0 {
		f := p.imageFunction(v.Invoke)
		call := Instruction{Op: OpIndirect, D: Reg(2 + n), A: 1, B: 2}
		if !f.validReflectCall(call, 0) || f.Name != "<reflect.Call>" || f.Size != 2+n+m ||
			len(f.Captures) != 0 || f.Variadic ||
			!slices.Equal(f.Params, []Kind{ReflectValueKind, ReferenceSlice}) || !slices.Equal(f.Results, []Kind{ReferenceSlice}) {
			return false
		}
		s.BindInvoker(f)
	}
	if v.Factory != 0 {
		f := p.imageFunction(v.Factory)
		matches := func(t *DynamicType, k Kind) bool { return t.Kind == k }
		call := Instruction{Op: OpIndirect, D: Reg(n + 2), A: Reg(n + 1), B: Reg(n + 2)}
		if !f.validReflectCall(call, Reg(n+3)) || f.Name != "reflect.makeFunc" || f.Size != n+3+m ||
			!f.MethodWrap || f.SignatureID == 0 ||
			len(f.Captures) != 1 || int(f.Captures[0].Dst) != n || f.Variadic != (s.Variadic != nil) ||
			!slices.EqualFunc(s.In, f.Params, matches) || !slices.EqualFunc(s.Out, f.Results, matches) {
			return false
		}
		s.BindFactory(f)
	}
	t.Signature = s
	return true
}

// The total frame size alone cannot distinguish input and output windows.
func (f *Function) validReflectCall(call Instruction, result Reg) bool {
	return f != nil && len(f.Operations) == 0 && len(f.Code) >= 4 &&
		f.Code[0].Op == OpBuiltin && f.Code[0].A == 0 && f.Code[1] == call &&
		f.Code[2].Op == OpBuiltin && f.Code[2].A == 1 &&
		f.Code[3] == (Instruction{Op: OpReturn, D: result})
}

func (f *Function) IsSelectQuery() bool {
	if len(f.Literals) != 1 || f.Code[0].Op != OpNativeQuery {
		return false
	}
	run, _ := f.Literals[0].Val.X.(NativeQuery)
	return queries.Targets[queries.Names[run]].Selects
}

type ImageOperation struct {
	Equal     *EqualPlan
	ArrayCast *ArrayCast
	Zero      *RecordZero
	View      *ViewPlan
	Address   *AddressPlan
	Print     *PrintPlan
	Sequence  *SequenceCall
	Bounds    *BoundsCheck
	Shape     *ImageRecord
}

func (o operation) saveImage() (ImageOperation, error) {
	var v ImageOperation
	var shape *RecordShape
	switch c := o.plan.(type) {
	case *AddressPlan:
		v.Address = c
	case *ViewPlan:
		v.View = c
	case *ArrayCast:
		v.ArrayCast = c
	case *EqualPlan:
		v.Equal = c
	case *PrintPlan:
		v.Print = c
	case *BoundsCheck:
		v.Bounds = c
	case *RecordZero:
		v.Zero, shape = c, c.Shape
	case *SequenceCall:
		v.Sequence, shape = c, c.Shape
	default:
		return v, fmt.Errorf("cannot persist local operation")
	}
	if shape != nil {
		rows, err := shape.SaveImage()
		v.Shape = &rows
		return v, err
	}
	return v, nil
}

func (v ImageOperation) Restore(n int) (operation, error) {
	var plan OperationPlan
	var target **RecordShape
	// Consume one variant and its payload. Any nonzero remainder is
	// ambiguous, including a record template on an unrelated operation.
	switch {
	case v.Address != nil:
		plan, v.Address = v.Address, nil
	case v.View != nil:
		plan, v.View = v.View, nil
	case v.ArrayCast != nil:
		plan, v.ArrayCast = v.ArrayCast, nil
	case v.Equal != nil:
		plan, v.Equal = v.Equal, nil
	case v.Print != nil:
		plan, v.Print = v.Print, nil
	case v.Bounds != nil:
		plan, v.Bounds = v.Bounds, nil
	case v.Zero != nil:
		plan, target, v.Zero = v.Zero, &v.Zero.Shape, nil
	case v.Sequence != nil:
		if v.Sequence.Kind.RecordSequence() {
			target = &v.Sequence.Shape
		}
		plan, v.Sequence = v.Sequence, nil
	}
	if v.Shape != nil && target != nil {
		shape, err := v.Shape.Restore()
		if err != nil {
			return operation{}, err
		}
		*target, v.Shape = shape, nil
	}
	if plan == nil || v != (ImageOperation{}) || !plan.valid(n) {
		return operation{}, fmt.Errorf("ixgo2: invalid bytecode operation")
	}
	return operation{run: plan.bind(), plan: plan}, nil
}

// The image stores only register operands and jump targets. Channels and
// communication values belong to the current frame.
func restoreSelection(v *bytecode.Select) (*Selection, error) {
	s := &Selection{Fallback: v.Fallback, Arms: make([]SelectArm, len(v.Arms))}
	for j, arm := range v.Arms {
		in, err := LinkInstruction(arm.Code)
		if err != nil {
			return nil, err
		}
		s.Arms[j] = SelectArm{in, arm.Target}
	}
	return s, nil
}

func (f *Function) ImageSelection(index Reg) *Selection {
	var s *Selection
	for _, l := range f.Literals {
		if l.Index != index {
			continue
		}
		if s != nil {
			return nil
		}
		s, _ = l.Val.X.(*Selection)
		if s == nil {
			return nil
		}
	}
	return s
}

// The fallback can occur anywhere in source order. Every other target
// follows its predecessor and cannot jump straight to the unwind epilogue.
func (f *Function) validImageSelect(pc int, index Reg) bool {
	s := f.ImageSelection(index)
	end := len(f.Code) - 1
	if s == nil || s.Fallback != 0 && (int(s.Fallback) <= pc || int(s.Fallback) >= end) {
		return false
	}
	for _, arm := range s.Arms {
		if int(arm.PC) <= pc || int(arm.PC) >= end || arm.PC == s.Fallback {
			return false
		}
		if arm.Op != OpChanRecvOK && arm.Op != OpChanSend || !f.ValidImageInstruction(pc, arm.Instruction) {
			return false
		}
		if arm.A == index || arm.D == index || arm.Op == OpChanRecvOK && arm.D+1 == index {
			return false
		}
		pc = int(arm.PC)
	}
	return true
}
