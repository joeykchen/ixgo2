package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type methodResults struct {
	decl, pass, call string
	slots            []string
	direct           bool
	getter           string      // frame setter for a single, unconverted value
	packed           valueObject // single public result with a payload packer
}

func resultList(names []string) string {
	if len(names) == 0 {
		return ""
	}
	if len(names) == 1 {
		return " " + names[0]
	}
	return " (" + strings.Join(names, ",") + ")"
}

// Read the complete native tuple before writing results to the frame. The
// script only needs to unpack the tuple when restoring object identity or records.
func (o *groupEmitter) results(tuple *types.Tuple, pass, call string, writeback *valueObject) (methodResults, error) {
	n := tuple.Len()
	result := methodResults{direct: n == 0}
	decl := make([]string, n)
	var unpackNames []string
	values := make([]string, n)
	native := make([]string, n)
	var stores strings.Builder
	// A single expression can feed its setter directly. Tuples, addressable
	// arrays and mutations must finish the Go call before touching the frame.
	store := func(slot slotType, name string, pack func(string) string) {
		single := n == 1 && writeback == nil && slot.canStoreCall()
		if single {
			name = call
		}
		if pack != nil {
			name = pack(name)
		}
		stmt := slot.writeValue(len(result.slots), name)
		if single {
			call = stmt
		} else {
			fmt.Fprintln(&stores, stmt)
		}
	}
	var wrapper string
	for i := range n {
		t := tuple.At(i).Type()
		name := fmt.Sprintf("r%d", i)
		native[i] = name
		if rec := o.recordValueResult(t); rec != nil {
			o.used["record:"+rec.entry] = true
			decl[i] = rec.name
			if len(rec.fields) == 0 {
				native[i] = "_"
			}
			fieldVars := make([]string, len(rec.fields))
			for k, field := range rec.fields {
				varName := fmt.Sprintf("r%d_%d", i, k)
				fieldVars[k] = varName
				unpackNames = append(unpackNames, varName)
				expr := name + "." + field.name
				if field.slot.converts(field.goType) {
					expr = field.slot.name + "(" + expr + ")"
				}
				fmt.Fprintln(&stores, field.slot.writeValue(len(result.slots), expr))
				result.slots = append(result.slots, field.slot.name)
			}
			values[i] = rec.name + "{" + strings.Join(fieldVars, ",") + "}"
			continue
		}
		if vo, ok := o.valueObjectResult(t); ok {
			decl[i] = o.valueTypeRef(vo)
			if n == 1 && vo.pkg == o.pkg && vo.packer != "" {
				result.direct, result.packed = true, vo
			}
			wrapper = "XgoWrap" + vo.scriptType
			if vo.pkg != o.pkg {
				wrapper = o.stub.importPkg(vo.pkg.Name(), vo.pkg.Path()) + "." + wrapper
			}
			unpackNames = append(unpackNames, name)
			store(describeSlot(anyType), name, vo.pack)
			values[i] = wrapper + "(" + name + ")"
			result.slots = append(result.slots, "any")
			continue
		}
		if handle := o.handle(t); handle != "" {
			if err := o.bindResultHandle(t, handle); err != nil {
				return methodResults{}, err
			}
			wrapper = "ixgenWrap" + strings.TrimPrefix(handle, "*")
			decl[i] = handle
			unpackNames = append(unpackNames, name)
			if types.IsInterface(t) {
				store(describeSlot(anyType), name, nil)
			} else {
				fmt.Fprintf(&stores, "if %[1]s==nil {f.SetAny(%[2]d,nil)} else {f.SetAny(%[2]d,%[1]s)}\n", name, len(result.slots))
			}
			values[i] = wrapper + "(" + name + ")"
			result.slots = append(result.slots, "any")
			continue
		}
		t, slot := o.resolve(t)
		if slot.converts(t) {
			if n == 1 {
				call = slot.name + "(" + call + ")"
			} else {
				native[i] = "raw" + name
				fmt.Fprintf(&stores, "%s:=%s(%s)\n", name, slot.name, native[i])
			}
		}
		if slot.name == "" {
			return methodResults{}, fmt.Errorf("unsupported result %d of type %s", i+1, t)
		}
		result.direct = n == 1 && !slot.converts(t) && (slot.basic != nil || slot.box == "Any")
		if result.direct && writeback == nil {
			if setter, cast := slot.frame(); cast == "" {
				result.getter = setter
			}
		}
		decl[i] = slot.name
		unpackNames = append(unpackNames, name)
		values[i] = name
		store(slot, name, nil)
		result.slots = append(result.slots, slot.name)
	}
	// A mutating adapter returns its receiver in a final private slot.
	// Assign it before constructing public results, even for empty records.
	if writeback != nil {
		result.direct = n == 0
		fmt.Fprintf(&stores, "f.SetAny(%d,%s)\n", len(result.slots), writeback.pack("recv"))
		result.slots = append(result.slots, "any")
		if len(unpackNames) == 0 {
			pass = "p.native=" + pass
		} else {
			pass = strings.Join(unpackNames, ",") + ",xgoNext:=" + pass + ";p.native=xgoNext"
		}
		if n != 0 {
			pass += ";return " + strings.Join(values, ",")
		}
	} else if n != 0 {
		switch {
		case len(unpackNames) == 0:
			pass += "; return " + strings.Join(values, ",")
		case slices.Equal(unpackNames, values):
			pass = "return " + pass
		case n == 1 && wrapper != "":
			pass = "return " + wrapper + "(" + pass + ")"
		default:
			pass = strings.Join(unpackNames, ",") + ":=" + pass + "; return " + strings.Join(values, ",")
		}
	}
	if stores.Len() != 0 {
		if len(unpackNames) != 0 {
			call = strings.Join(native, ",") + ":=" + call
		}
		call += "\n" + stores.String()
	}
	result.decl, result.pass, result.call = resultList(decl), pass, call
	return result, nil
}

// Discovery and emission must agree on every possible concrete result.
// One incomplete implementation rules out the whole interface.
func (o *groupEmitter) resultImplementations(t types.Type, handle string) ([]string, error) {
	name := strings.TrimPrefix(handle, "*")
	n, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !n.Exported() || n.IsAlias() {
		return nil, fmt.Errorf("expected a local named pointer or interface result, got %s", handle)
	}
	var concrete []string
	if iface, ok := t.Underlying().(*types.Interface); ok && iface.IsMethodSet() {
		for _, typ := range slices.Sorted(maps.Keys(o.stub.direct)) {
			named, ok := o.pkg.Scope().Lookup(typ).(*types.TypeName)
			if !ok || !types.Implements(types.NewPointer(named.Type()), iface) {
				continue
			}
			for method := range iface.Methods() {
				if method.Exported() && !o.stub.direct[typ][method.Name()] {
					return nil, fmt.Errorf("interface %s requires %s.%s", name, typ, method.Name())
				}
			}
			concrete = append(concrete, typ)
		}
		if len(concrete) == 0 {
			return nil, fmt.Errorf("no direct object binding implements %s", name)
		}
		if _, exists := o.stub.owners[name]; exists {
			return nil, fmt.Errorf("interface result %s cannot also be a concrete receiver", name)
		}
	} else {
		_, record := n.Type().Underlying().(*types.Struct)
		if _, ok := t.(*types.Pointer); !ok || !record {
			return nil, fmt.Errorf("expected a pointer or interface result, got %s", handle)
		}
		concrete = []string{name}
	}
	for _, typ := range concrete {
		if o.stub.direct[typ] == nil {
			return nil, fmt.Errorf("returning *%s requires a direct object binding", typ)
		}
		if value := o.stub.owners[typ]; value != nil {
			return nil, fmt.Errorf("returning *%s conflicts with the script_type of value %s", typ, value.Name())
		}
		if o.stub.hasType(typ) && !o.stub.plainHandle(typ) {
			return nil, fmt.Errorf("returning *%s requires generated object storage", typ)
		}
	}
	return concrete, nil
}

// Concrete and interface results share a per-instance identity index.
func (o *groupEmitter) bindResultHandle(t types.Type, handle string) error {
	o.used[handle] = true
	// A wrapper for *T is keyed by T, so a value result T still needs validation.
	isInterface := types.IsInterface(t)
	if isInterface && o.stub.wrapped[handle] {
		return nil
	}
	concrete, err := o.resultImplementations(t, handle)
	if err != nil {
		return err
	}
	if o.stub.wrapped == nil {
		o.stub.wrapped = make(map[string]bool)
	}
	for _, typ := range concrete {
		if err := o.pointerResult(typ); err != nil {
			return err
		}
	}
	if isInterface {
		return o.interfaceResult(handle, t, concrete)
	}
	return nil
}

func (o *groupEmitter) pointerResult(name string) error {
	if o.stub.wrapped[name] {
		return nil
	}
	symbol, err := o.g.claimGenerated(o.pkg, "XgoHandle"+name)
	if err != nil {
		return err
	}
	fmt.Fprintf(&o.g.calls, "%q:ixgo2.HostHandle[%s.%s](),\n", symbol, o.g.importAlias(o.pkg), name)
	o.stub.wrapped[name] = true
	fmt.Fprintf(o.stub, `
func(p *%[1]s) XgoNative() any {
 if p==nil{return XgoHandle%[1]s(nil,nil)}
 return p.native
}
func(p *%[1]s) XgoAttach(v any) {
 if p==nil{panic("nil %[1]s receiver")}
 if XgoHandle%[1]s(p,v).(*%[1]s)!=p{panic("duplicate %[1]s handle")}
}
func ixgenWrap%[1]s(h any) *%[1]s {
 if h==nil {return nil}
 return XgoHandle%[1]s((*%[1]s)(nil),h).(*%[1]s)
}
`, name)
	return nil
}

// Keep Go's distinction between a nil interface and an interface containing
// a nil pointer. Only explicitly bound concrete objects can cross this edge.
func (o *groupEmitter) interfaceResult(name string, iface types.Type, concrete []string) error {
	g, pkg := o.g, o.pkg
	sym := "Xgo" + name + "Kind"
	key, err := g.claimGenerated(pkg, sym)
	if err != nil {
		return err
	}
	o.stub.wrapped[name] = true
	if !o.stub.hasType(name) {
		if err := g.claim(pkg.Path() + "." + name); err != nil {
			return err
		}
		o.stub.declareInterface(name, scriptInterface{receiver: concrete[0], methods: methodNames(types.NewMethodSet(iface))})
	}
	fmt.Fprintf(o.stub, "\nfunc ixgenWrap%s(v any) %s {if v==nil{return nil}; switch %s(v){\n", name, name, sym)
	// A stored bytecode image must still recognize its original types
	// when the host adds another implementation earlier in sort order.
	fmt.Fprintf(&g.calls, "%q:ixgo2.HostFunc[func(any) string](func(f ixgo2.CallFrame){switch x:=f.Any(0).(type){\n", key)
	for _, typ := range concrete {
		fmt.Fprintf(&g.calls, "case *%s.%s: if x==nil {f.SetString(0,%q)} else {f.SetString(0,%q)}\n", g.importAlias(pkg), typ, "nil *"+typ, typ)
		fmt.Fprintf(o.stub, "case %q:return ixgenWrap%s(v)\ncase %q: return (*%s)(nil)\n", typ, typ, "nil *"+typ, typ)
	}
	fmt.Fprintln(&g.calls, `default:f.SetString(0,"")}}),`)
	fmt.Fprintf(o.stub, "}; panic(%q)}\n", "unbound implementation of "+pkg.Path()+"."+name)
	return nil
}

type scriptInterface struct {
	receiver string
	methods  []string
	handle   bool
}

func (stub *scriptPackage) declareInterface(name string, decl scriptInterface) {
	if stub.interfaces == nil {
		stub.interfaces = make(map[string]scriptInterface)
	}
	stub.decls[name] = token.TYPE
	stub.interfaces[name] = decl
}

// Reserve complete grants first. An interface mixing generated and source
// methods needs a source declaration, as do callers using it as a parameter.
func (stub *scriptPackage) projectInterfaces(names []string) map[string]bool {
	direct := make(map[string]bool)
	for _, name := range names {
		decl := stub.interfaces[name]
		if len(decl.methods) == 0 || slices.ContainsFunc(decl.methods, func(method string) bool {
			m := stub.methods[decl.receiver+"."+method]
			return m == nil || m.handle == nil || m.projection != ""
		}) {
			continue
		}
		direct[name] = true
		for _, method := range decl.methods {
			stub.methods[decl.receiver+"."+method].projection = name
		}
	}
	for changed := true; changed; {
		changed = false
		for _, m := range stub.methods {
			if m.handle == nil || m.fallback == "" {
				continue
			}
			for _, arg := range m.inputs {
				if stub.interfaces[arg].handle && !direct[arg] {
					delete(direct, m.projection)
					m.handle = nil
					changed = true
					break
				}
			}
		}
	}
	return direct
}

// Finish after all receivers. Interface methods use the exact script
// signatures selected for the concrete type, including callbacks and handles.
func (stub *scriptPackage) finishObjects() {
	for name, h := range stub.handles {
		if stub.storage[name] == nil && !stub.wrapped[name] {
			h.Access = ixgo2.OptionalHandle
		}
	}
	names := slices.Sorted(maps.Keys(stub.interfaces))
	direct := stub.projectInterfaces(names)
	for _, name := range names {
		decl := stub.interfaces[name]
		if direct[name] {
			if decl.handle {
				h := stub.methods[decl.receiver+"."+decl.methods[0]].handle
				(&scriptMethod{handle: h, name: "XgoNative", projection: name}).bind()
			}
			continue
		}
		fmt.Fprintf(stub, "\ntype %s interface {\n", name)
		if decl.handle {
			fmt.Fprintln(stub, "XgoNative() any")
		}
		for _, method := range decl.methods {
			key := decl.receiver + "." + method
			if m := stub.methods[key]; m != nil {
				if m.projection == name {
					m.projection = ""
				}
				fmt.Fprintln(stub, m.signature)
			} else if src, ok := stub.sourceMethods[key]; ok {
				fmt.Fprintln(stub, src.signature(stub))
			}
		}
		fmt.Fprintln(stub, "}")
	}
	for _, key := range slices.Sorted(maps.Keys(stub.methods)) {
		m := stub.methods[key]
		if m.handle != nil {
			m.bind()
		} else {
			stub.writeMethod(m.fallback, m.callbacks)
		}
	}
}
