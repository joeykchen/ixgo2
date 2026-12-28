package engine

import (
	"fmt"
	"go/token"
	"reflect"
	"slices"
	"strings"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
)

func (o HostOrigin) resolve(bindings Bindings) (any, error) {
	return (&imageLinker{bindings: bindings}).resolveHost(o)
}

func (link *imageLinker) resolveHost(o HostOrigin) (any, error) {
	if o.Private {
		return nil, fmt.Errorf("ixgo2: private library adapter %q", o.Name)
	}
	if o.External && strings.HasPrefix(o.Name, "#") {
		// Each image gets the methods permitted by its own bindings.
		// An empty method set fails the first lookup and stops the link.
		if link.contracts == nil {
			link.contracts = ContractMethods(link.bindings)
		}
		if method, ok := link.contracts[o.Name]; ok {
			return method.Func.Interface(), nil
		}
		return nil, fmt.Errorf("ixgo2: missing contract for %s", o.Name)
	}
	v, ok := link.bindings[o.Name]
	// Older hosts supplied os.Getenv as a native import. Its built-in
	// implementation can only see the instance's private configuration.
	if !ok && (!o.External || o.Name == "os.Getenv" && !o.Linked) {
		if o.Name == "print" || o.Name == "println" {
			v = BuiltinOutput{invoke: hostabi.BuiltinPrinter(nil, o.Name == "println")}
		} else {
			v = standardBindings[o.Name]
		}
	}
	v = o.selectBinding(v)
	if v == nil {
		return nil, fmt.Errorf("ixgo2: missing host binding %q", o.Name)
	}
	return v, nil
}

func (o HostOrigin) selectBinding(v any) any {
	if pair, ok := v.(LinkBinding); ok {
		if o.Linked {
			return pair.Target
		}
		return pair.Default
	}
	return v
}

// BindingMode distinguishes adapters with identical Go signatures.
func (o HostOrigin) BindingMode(bindings Bindings) string {
	value := o.selectBinding(bindings[o.Name])
	if v, ok := value.(ValueMethod); ok {
		value = v.fn
	}
	switch b := value.(type) {
	case hostabi.ValueType:
		if b.Record {
			return "record"
		}
		if b.Pack != nil {
			return "payload"
		}
		return "wrapped"
	case HostPredicate, HostAction, scalarBinding:
		return "frame"
	case HostSpec:
		switch {
		case b.InvokeWithContext != nil:
			if b.Async {
				return "async-context"
			}
			return "context"
		case b.Async:
			return "async"
		case b.Invoke != nil:
			return "frame"
		case b.Direct:
			return "scalar"
		}
	case FormatBinding:
		return "format"
	case Procedure:
		return "procedure"
	case BuiltinOutput:
		return "print"
	}
	return "native"
}

func (s *HostCallPlan) Link(bindings Bindings) (NativeCall, error) {
	return s.link(&imageLinker{bindings: bindings}, &Host{})
}

// Only adjacent calls in one function share a resolved host. Each site
// checks its own argument layout and binds its own registers.
func (s *HostCallPlan) link(link *imageLinker, last *Host) (NativeCall, error) {
	if s.Table {
		last.Origin = HostOrigin{}
		if s.Origin != (HostOrigin{}) || s.Boxed != nil || s.Y != 0 {
			return NativeCall{}, fmt.Errorf("ixgo2: invalid table field call")
		}
		return tableCall(s.X), nil
	}
	if s.Origin.Private {
		last.Origin = HostOrigin{}
		return s.linkLibrary()
	}
	verified := s.Origin.Name != "" && s.Origin == last.Origin
	if !verified {
		v, err := link.resolveHost(s.Origin)
		if err != nil {
			return NativeCall{}, err
		}
		prevType, prevSig := last.Native, last.Origin.Signature
		*last, err = BindNative(s.Origin.Name, v)
		if err != nil {
			return NativeCall{}, err
		}
		// Different functions can share a signature, never their implementation.
		verified = prevType != nil && prevType == last.Native && prevSig != "" && prevSig == s.Origin.Signature
	}
	compatible := last.Call != nil
	if s.Boxed != nil {
		compatible = last.Boxed != nil && s.Boxed.matches(last.Native, last.MaxArgs)
	}
	if !compatible || !verified && last.CallSignature() != s.Origin.Signature {
		return NativeCall{}, fmt.Errorf("ixgo2: incompatible host binding %q: expected %s", s.Origin.Name, s.Origin.Signature)
	}
	last.Origin = s.Origin
	return s.Bind(*last), nil
}

func (s HostCallPlan) Valid(size, d int) bool {
	if d+s.Out > size {
		return false
	}
	if c := s.Boxed; c != nil {
		for _, p := range c.Args {
			if int(p.Index) >= size || p.Kind == Void || p.Kind == Tuple || p.Kind == Callable || p.Kind.ScriptContainer() {
				return false
			}
		}
		return !c.Spread || int(c.Tail) < size
	}
	switch s.In {
	case 0:
		return true
	case 2:
		return int(s.X) < size && int(s.Y) < size
	default:
		return int(s.X)+s.In <= size
	}
}

func (o HostOrigin) address(bindings Bindings) (any, error) {
	v, err := o.resolve(bindings)
	if err != nil {
		return nil, err
	}
	if !hostabi.IsVariable(reflect.TypeOf(v)) || reflect.ValueOf(v).IsNil() || reflect.TypeOf(v).String() != o.Signature {
		return nil, fmt.Errorf("ixgo2: incompatible host variable %q: expected %s", o.Name, o.Signature)
	}
	return v, nil
}

// Match the registered handle. Different closures may share an entry PC.
func QueryName(run NativeQuery) (string, error) {
	if name, ok := queries.Load().Names[run]; ok {
		return name, nil
	}
	return "", fmt.Errorf("unknown native query")
}

func (f *Function) QueryTarget(name string) (NativeQuery, error) {
	table := queries.Load()
	q, ok := table.Targets[name]
	if !ok && table == &coreQueries && strings.Contains(name, "reflect.") {
		return NativeQuery{}, fmt.Errorf("ixgo2: bytecode query %q requires importing github.com/joeykchen/ixgo2/runtime/scriptreflect", name)
	}
	if ok && f.validQuery(name[strings.LastIndexByte(name, '.')+1:], q.Sig) {
		return q.Run, nil
	}
	return NativeQuery{}, fmt.Errorf("ixgo2: invalid bytecode query %q", name)
}

// queryFrame emits a single literal after its shared argument/result window.
func (f *Function) validImageQuery(index Reg) bool {
	if len(f.Literals) != 1 || f.Literals[0].Index != index || int(index) != max(len(f.Params), len(f.Results)) {
		return false
	}
	q, _ := f.Literals[0].Val.X.(NativeQuery)
	return q.Valid()
}

type ImageCallback struct {
	Origin HostOrigin
	Method int // one-based wrapper ID, zero for plain callbacks
}

func (c *CallbackHost) saveImage(p *Program) (*ImageCallback, error) {
	if c.Origin.Name == "" {
		return nil, fmt.Errorf("ixgo2: unnamed callback")
	}
	if c.Method != nil && c.Method.Module != p {
		return nil, fmt.Errorf("ixgo2: callback belongs to another program")
	}
	return &ImageCallback{Origin: c.Origin, Method: c.Method.imageID()}, nil
}

func (f *Function) LoadCallback(info *ImageCallback, bindings Bindings) (*CallbackHost, error) {
	o := info.Origin
	if o.Name == "" || !f.callbackWrapper() {
		return nil, fmt.Errorf("ixgo2: invalid callback literal")
	}
	h, method, err := BindOverride(o.Name, bindings[o.Name])
	if err != nil || h.Callback == nil || h.Callback.Origin != o {
		return nil, fmt.Errorf("ixgo2: incompatible callback %q", o.Name)
	}
	if method != "" || info.Method != 0 {
		target := f.Module.imageFunction(info.Method)
		if target == nil || method == "" || target.Name != method {
			return nil, fmt.Errorf("ixgo2: incompatible method callback %q", o.Name)
		}
		h.Callback.Method = target
	}
	return h.Callback, nil
}

// Validate the receiver capture and dispatch chain after all target
// literals have been linked, including forward references.
func (f *Function) validCallbackMethod() bool {
	if f.Variadic || len(f.Params)+len(f.Results) != 0 || len(f.Captures) != 1 || len(f.Literals) != 1 || len(f.Code) < 3 {
		return false
	}
	site, ok := f.Literals[0].Val.X.(MethodSite)
	read, resolve, call := f.Code[0], f.Code[1], f.Code[2]
	return ok && !site.Direct && site.Key.ID == f.Name && site.Key.Signature > 0 &&
		read.Op == OpReadCell && read.A == f.Captures[0].Dst &&
		resolve.Op == OpResolveMethod && resolve.A == read.D && resolve.B == f.Literals[0].Index &&
		call.Op == OpIndirect && call.A == resolve.D && call.B == resolve.A
}

// Validate the complete loop, including the wait channel and result
// window, against the same layout used to emit it.
func (f *Function) validImageCallback(pc int, in Instruction) bool {
	n := len(f.Params)
	if pc != 0 || len(f.Literals) != 1 || f.Literals[0].Index != in.D || int(in.D)+1 != f.Size {
		return false
	}
	target, _ := f.Literals[0].Val.X.(*CallbackHost)
	if target == nil || target.run == nil || target.layout == nil {
		return false
	}
	body := target.body(Reg(n))
	if len(f.Code) != len(body)+2 || in != body[0] || !slices.Equal(f.Code[:len(body)], body) || f.Code[len(body)] != (Instruction{Op: OpReturn}) {
		return false
	}
	if target.Method != nil {
		return !f.Variadic && n == 1 && f.Params[0] == AnyKind && len(f.Results) == 0 && target.Method.validCallbackMethod()
	}
	p := target.layout
	return f.Variadic == p.Type.IsVariadic() && slices.Equal(f.Params, p.In) && slices.Equal(f.Results, p.Out)
}

func validDirectFields(fields []Kind) bool {
	for _, k := range fields {
		if !ValidDirectKind(k) {
			return false
		}
	}
	return true
}

// bindDirect starts each wrapper with one call using the parameter
// registers directly and returning into the immediately following slots.
func (f *Function) directWindow(index Reg) bool {
	if len(f.Code) == 0 {
		return false
	}
	in := f.Code[0]
	return in.Op == OpDirectCall && in.A == index && in.B == 0 && int(in.D) == len(f.Params) &&
		int(index) == len(f.Params)+len(f.Results) && int(index) < f.Size
}

func (p DirectParam) matches(k Kind, result bool) bool {
	if p.Kind == Structure {
		want := Structure
		if p.Pointer {
			want = PointerKind
		}
		return k == want && len(p.Fields) < 1<<16 && validDirectFields(p.Fields)
	}
	return !p.Pointer && len(p.Fields) == 0 && k == p.Kind && (ValidDirectKind(k) || result && k == Void || !result && k == InterfaceKind)
}

func (s *functionLayout) valid(f *Function, index Reg) bool {
	if !s.Origin.External || s.Origin.Private || s.Origin.Signature != "" || s.Origin.Name == "" {
		return false
	}
	if !f.directWindow(index) || len(s.Params) != len(f.Params) || len(f.Results) > 1 {
		return false
	}
	for i, k := range f.Params {
		if !s.Params[i].matches(k, false) {
			return false
		}
	}
	result := Void
	if len(f.Results) > 0 {
		result = f.Results[0]
	}
	return s.Result.matches(result, true)
}

func (s *functionLayout) link(f *Function, index Reg, hosts Bindings) (*BoundFunc, error) {
	if !s.valid(f, index) {
		return nil, fmt.Errorf("ixgo2: invalid direct function layout %q", s.Origin.Name)
	}
	value, err := s.Origin.resolve(hosts)
	if err != nil {
		return nil, err
	}
	fn, ok := value.(DirectFunc)
	if !ok || fn == nil {
		return nil, fmt.Errorf("ixgo2: expected direct function binding %q", s.Origin.Name)
	}
	return &BoundFunc{Invoke: fn, functionLayout: *s}, nil
}

func (a *methodLayout) matches(method string, k Kind, body *Function) bool {
	receiver := a.Receiver
	if a.Pointer {
		receiver = PointerKind
	}
	if k != receiver || !strings.HasSuffix(a.Name, "."+method) || len(body.Params) == 0 {
		return false
	}
	if body.Params[0] != receiver || !slices.Equal(body.Params[1:], a.Params) {
		return false
	}
	return len(body.Results) == 0 && a.Result == Void || len(body.Results) == 1 && body.Results[0] == a.Result
}

func (a *methodLayout) valid() bool {
	_, selector := hostabi.SplitMethod(a.Name)
	recv, method, _ := strings.Cut(selector, ".")
	if a.Pointer {
		if !strings.HasPrefix(recv, "(*") || !strings.HasSuffix(recv, ")") {
			return false
		}
		recv = recv[2 : len(recv)-1]
	}
	if !token.IsIdentifier(recv) || recv == "_" || !token.IsIdentifier(method) || !token.IsExported(method) {
		return false
	}
	if a.Receiver != Structure && (!ValidDirectKind(a.Receiver) || len(a.Fields) != 0) {
		return false
	}
	if a.Result != Void && !ValidDirectKind(a.Result) {
		return false
	}
	if len(a.Fields) >= 1<<16 || len(a.Params) >= 1<<16 {
		return false
	}
	fields := a.Fields
	// Only the first receiver field can carry a host handle. Function
	// parameters and results keep the narrower direct-method contract.
	if len(fields) > 0 && fields[0] == AnyKind {
		fields = fields[1:]
	}
	return validDirectFields(fields) && validDirectFields(a.Params)
}

func (a *methodLayout) link(hosts Bindings) (*BoundMethod, error) {
	if !a.valid() {
		return nil, fmt.Errorf("ixgo2: invalid direct method %q", a.Name)
	}
	fn, ok := hosts[a.Name].(DirectMethod)
	if !ok || fn == nil {
		return nil, fmt.Errorf("ixgo2: expected direct method binding %q", a.Name)
	}
	return &BoundMethod{methodLayout: *a, Invoke: fn}, nil
}

// Persist field declarations and wrapper indexes, never a returned table.
type ImageFactory struct {
	Name, Table string
	Fields      []imageFactoryField
}
type imageFactoryField struct {
	Function                   Reg
	Name, Tag, Type, Signature string
}

func (t *TableFactory) SaveImage() *ImageFactory {
	native := t.Fn.Type().Out(0).Elem()
	v := &ImageFactory{Name: t.Name, Table: native.Name()}
	for i, field := range t.Fields {
		f := native.Field(i)
		v.Fields = append(v.Fields, imageFactoryField{field.Fn.ID, f.Name, string(f.Tag), f.Type.Name(), field.Type.String()})
	}
	return v
}

func (v *ImageFactory) Link(f *Function, index Reg, hosts Bindings) (*TableFactory, error) {
	if v.Name == "" || v.Table == "" || !f.directWindow(index) || len(f.Params) != 0 || len(f.Results) != 1 || f.Results[0] != PointerKind {
		return nil, fmt.Errorf("ixgo2: invalid table factory %q", v.Name)
	}
	value, err := (HostOrigin{Name: v.Name, External: true}).resolve(hosts)
	if err != nil {
		return nil, err
	}
	if !hostabi.IsStructFactory(value) || reflect.ValueOf(value).IsNil() {
		return nil, fmt.Errorf("ixgo2: expected table factory %q", v.Name)
	}
	fn := reflect.ValueOf(value)
	ptr := fn.Type().Out(0)
	native := ptr.Elem()
	if ptr.Name() != "" || native.Name() != v.Table || len(v.Fields) == 0 || len(v.Fields) != native.NumField() {
		return nil, fmt.Errorf("ixgo2: invalid table type %q", v.Table)
	}
	out := &TableFactory{Name: v.Name, Fn: fn}
	for i, d := range v.Fields {
		field := native.Field(i)
		typ := d.verify(field, native.PkgPath())
		if typ == nil || int(d.Function) >= len(f.Module.code.Funcs) {
			return nil, fmt.Errorf("ixgo2: invalid table field %s.%s", v.Table, d.Name)
		}
		wrapper := f.Module.code.Funcs[d.Function]
		if wrapper.Name != v.Table+"."+d.Name || !wrapper.matchesTableField(typ) {
			return nil, fmt.Errorf("ixgo2: invalid table wrapper %s.%s", v.Table, d.Name)
		}
		out.Fields = append(out.Fields, FactoryField{typ, wrapper})
	}
	return out, nil
}

func (d imageFactoryField) verify(field reflect.StructField, path string) reflect.Type {
	if !field.IsExported() || field.Anonymous || field.Name != d.Name || string(field.Tag) != d.Tag {
		return nil
	}
	t := TableFieldType(field.Type, d.Type, path)
	if t == nil || t.String() != d.Signature {
		return nil
	}
	return t
}

func (f *Function) matchesTableField(t reflect.Type) bool {
	return len(f.CallPlans) == 1 && f.CallPlans[0].Table && !f.Variadic &&
		fieldKinds(f.Params, t.NumIn(), t.In) && fieldKinds(f.Results, t.NumOut(), t.Out)
}

func fieldKinds(kinds []Kind, n int, at func(int) reflect.Type) bool {
	if len(kinds) != n {
		return false
	}
	for i, k := range kinds {
		if hostKind(at(i)) != k {
			return false
		}
	}
	return true
}

// LayoutSignature describes the image ABI without live function addresses or
// image-local function IDs. Only the publication path formats these layouts.
func (s *functionLayout) LayoutSignature() string {
	return fmt.Sprintf("%v -> %v", s.Params, s.Result)
}

func (m *methodLayout) LayoutSignature() string {
	return fmt.Sprintf("receiver=%v pointer=%t fields=%v %v -> %v", m.Receiver, m.Pointer, m.Fields, m.Params, m.Result)
}

func (v *ImageFactory) LayoutSignature() string {
	var b strings.Builder
	b.WriteString(v.Table)
	for _, f := range v.Fields {
		fmt.Fprintf(&b, " %q %q %q %q", f.Name, f.Tag, f.Type, f.Signature)
	}
	return b.String()
}
