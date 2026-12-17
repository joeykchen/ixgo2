package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
)

type methodResults struct {
	decl, pass, call string
	slots            []string
	direct           bool
	packed           valueObject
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
	var wrapper string
	for i := range n {
		t := tuple.At(i).Type()
		name := fmt.Sprintf("r%d", i)
		native[i] = name
		if rec, ok := o.recordValueResult(t); ok {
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
			fmt.Fprintf(&stores, "f.SetAny(%d,%s)\n", len(result.slots), vo.pack(name))
			values[i] = wrapper + "(" + name + ")"
			result.slots = append(result.slots, "any")
			continue
		}
		if handle := o.handle(t); handle != "" {
			var write string
			var err error
			wrapper, write, err = o.resultHandle(t, handle, len(result.slots), i)
			if err != nil {
				return methodResults{}, err
			}
			decl[i] = handle
			unpackNames = append(unpackNames, name)
			fmt.Fprintln(&stores, write)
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
		decl[i] = slot.name
		unpackNames = append(unpackNames, name)
		values[i] = name
		fmt.Fprintln(&stores, slot.writeValue(len(result.slots), name))
		result.slots = append(result.slots, slot.name)
	}
	// A mutating adapter returns its receiver in a final private slot.
	// Assign it before constructing public results, even for empty records.
	if writeback != nil {
		result.direct, result.packed = n == 0, *writeback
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
	if len(unpackNames) != 0 {
		call = strings.Join(native, ",") + ":=" + call
	}
	if stores.Len() != 0 {
		call += "\n" + stores.String()
	}
	result.decl, result.pass, result.call = resultList(decl), pass, call
	return result, nil
}

// Result wrappers and their identity tables live in the interpreted package.
// Each Program.New starts with fresh tables, even after bytecode reload.
func (o *groupEmitter) resultHandle(t types.Type, handle string, slotIndex, resIndex int) (string, string, error) {
	o.used[handle] = true
	name := strings.TrimPrefix(handle, "*")
	n, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || !n.Exported() || n.IsAlias() {
		return "", "", fmt.Errorf("expected a local named pointer or interface result, got %s", handle)
	}
	if iface, ok := t.Underlying().(*types.Interface); ok && iface.IsMethodSet() {
		if err := o.interfaceResult(name, iface); err != nil {
			return "", "", err
		}
		return "ixgenWrap" + name, fmt.Sprintf("f.SetAny(%d,r%d)", slotIndex, resIndex), nil
	}
	_, record := n.Type().Underlying().(*types.Struct)
	if _, ok := t.(*types.Pointer); !ok || !record {
		return "", "", fmt.Errorf("expected a pointer or interface result, got %s", handle)
	}
	if err := o.pointerResult(name); err != nil {
		return "", "", err
	}
	return "ixgenWrap" + name, fmt.Sprintf("if r%d==nil {f.SetAny(%d,nil)} else {f.SetAny(%d,r%d)}", resIndex, slotIndex, slotIndex, resIndex), nil
}

func (o *groupEmitter) pointerResult(name string) error {
	if o.stub.wrapped[name] {
		return nil
	}
	if o.stub.direct[name] == nil {
		return fmt.Errorf("returning *%s requires a direct object binding", name)
	}
	if o.stub.hasType(name) && !slices.Contains(o.stub.accessors, name) {
		return fmt.Errorf("returning *%s requires generated object storage", name)
	}
	key, err := o.g.claimGenerated(o.pkg, "XgoNil"+name)
	if err != nil {
		return err
	}
	fmt.Fprintf(&o.g.calls, "%q:ixgo2.HostFunc[func() any](func(f ixgo2.CallFrame){ f.SetAny(0,(*%s.%s)(nil)) }),\n", key, o.g.importAlias(o.pkg), name)
	o.stub.wrapped[name] = true
	fmt.Fprintf(o.stub, `
var ixgen%[1]sHandles = make(map[any]*%[1]s)
func(p *%[1]s) XgoNative() any {
 if p==nil{return XgoNil%[1]s()}
 return p.native
}
func(p *%[1]s) XgoAttach(v any) {
 if prev:=ixgen%[1]sHandles[v];prev!=nil && prev!=p {panic("duplicate %[1]s handle")}
 if p.native!=nil && ixgen%[1]sHandles[p.native]==p {delete(ixgen%[1]sHandles,p.native)}
 p.native=v
 if v!=nil{ixgen%[1]sHandles[v]=p}
}
func ixgenWrap%[1]s(h any) *%[1]s {
 if h==nil {return nil}
 if p:=ixgen%[1]sHandles[h];p!=nil{return p}
 p:=new(%[1]s)
 p.XgoAttach(h)
 return p
}
`, name)
	return nil
}

// Keep Go's distinction between a nil interface and an interface containing
// a nil pointer. Only explicitly bound concrete objects can cross this edge.
func (o *groupEmitter) interfaceResult(name string, iface *types.Interface) error {
	g, pkg := o.g, o.pkg
	sym := "Xgo" + name + "Kind"
	if o.stub.wrapped[name] {
		return nil
	}
	key, err := g.claimGenerated(pkg, sym)
	if err != nil {
		return err
	}
	o.stub.wrapped[name] = true
	var concrete []string
	for _, typ := range slices.Sorted(maps.Keys(o.stub.direct)) {
		named, ok := pkg.Scope().Lookup(typ).(*types.TypeName)
		if !ok || !types.Implements(types.NewPointer(named.Type()), iface) {
			continue
		}
		for method := range iface.Methods() {
			if method.Exported() && !slices.Contains(o.stub.direct[typ], method.Name()) {
				return fmt.Errorf("interface %s requires %s.%s", name, typ, method.Name())
			}
		}
		if err := o.pointerResult(typ); err != nil {
			return err
		}
		concrete = append(concrete, typ)
	}
	if len(concrete) == 0 {
		return fmt.Errorf("no direct object binding implements %s", name)
	}
	if !o.stub.hasType(name) {
		if err := g.claim(pkg.Path() + "." + name); err != nil {
			return err
		}
		o.stub.declareInterface(name, scriptInterface{receiver: concrete[0], methods: methodNames(types.NewMethodSet(iface))})
	} else if slices.Contains(o.stub.accessors, name) {
		return fmt.Errorf("interface result %s cannot also be a concrete receiver", name)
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

// Finish after all receivers. Interface methods use the exact script
// signatures selected for the concrete type, including callbacks and handles.
func (stub *scriptPackage) finishObjects() {
	for _, name := range stub.accessors {
		if !stub.wrapped[name] {
			fmt.Fprintf(stub, `
func (p *%[1]s) XgoAttach(v any) {p.native=v}
func (p *%[1]s) XgoNative() any {if p==nil{return nil};return p.native}
`, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(stub.interfaces)) {
		fmt.Fprintf(stub, "\ntype %s interface {\n", name)
		decl := stub.interfaces[name]
		if decl.handle {
			fmt.Fprintln(stub, "XgoNative() any")
		}
		for _, method := range decl.methods {
			if sig := stub.methods[decl.receiver+"."+method]; sig != "" {
				fmt.Fprintln(stub, sig)
			}
		}
		fmt.Fprintln(stub, "}")
	}
}
