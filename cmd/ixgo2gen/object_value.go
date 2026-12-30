package main

import (
	"bytes"
	"fmt"
	"go/types"
	"slices"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func valueConstructor(fn *types.Func, t types.Type) bool {
	return fn != nil && fn.Signature().TypeParams().Len() == 0 && tupleMatches(fn.Signature().Results(), t)
}

func cloneMethod(fn *types.Func, t types.Type) bool {
	sig, ptr := fn.Signature(), types.NewPointer(t)
	return types.Identical(sig.Recv().Type(), ptr) && tupleMatches(sig.Params(), ptr) && sig.Results().Len() == 0
}

func payloadConstructor(fn *types.Func, t types.Type) bool {
	return valueConstructor(fn, t) && tupleMatches(fn.Signature().Params(), anyType)
}

func payloadGetter(fn *types.Func, t types.Type) bool {
	sig := fn.Signature()
	return types.Identical(sig.Recv().Type(), t) && sig.Params().Len() == 0 && tupleMatches(sig.Results(), anyType)
}

func payloadSetter(fn *types.Func, t types.Type) bool {
	sig := fn.Signature()
	return fn.Name() == "Set" && tupleMatches(sig.Params(), anyType) && sig.Results().Len() == 0 &&
		types.Identical(sig.Recv().Type(), types.NewPointer(t))
}

// A payload object represents one any value. NewT unpacks an existing T
// once, the getter reads its payload, and Set, when selected, replaces it.
// Ordinary value objects keep the native struct.
func (o *groupEmitter) prepareValue(r *receiver, obj objectBinding) error {
	if !obj.Value {
		return fmt.Errorf("payload, watch and clone require value")
	}
	t := o.pkg.Scope().Lookup(r.name).Type()
	if obj.Payload != "" {
		if obj.Resolve != "" {
			return fmt.Errorf("payload already supplies a resolver")
		}
		read := r.set.Lookup(nil, obj.Payload)
		if read == nil || !read.Obj().Exported() || !slices.Contains(r.methods, obj.Payload) {
			return fmt.Errorf("payload requires a selected getter %q", obj.Payload)
		}
		if !payloadGetter(read.Obj().(*types.Func), t) {
			return fmt.Errorf("expected payload getter (%s).%s() any", r.name, obj.Payload)
		}
		fn, _ := o.pkg.Scope().Lookup("New" + r.name).(*types.Func)
		if !payloadConstructor(fn, t) {
			return fmt.Errorf("expected payload constructor New%s(any) %s", r.name, r.name)
		}
	}
	if obj.Watch && obj.Resolve != "" {
		return fmt.Errorf("watch requires native or payload storage")
	}
	if obj.Clone != "" {
		sel := r.set.Lookup(nil, obj.Clone)
		if sel == nil || !sel.Obj().Exported() || !slices.Contains(r.methods, obj.Clone) {
			return fmt.Errorf("clone requires a selected method %q", obj.Clone)
		}
		if !cloneMethod(sel.Obj().(*types.Func), t) {
			return fmt.Errorf("expected clone method (*%s).%s(*%s)", r.name, obj.Clone, r.name)
		}
		if r.mutating == nil {
			r.mutating = make(map[string]bool)
		}
		r.mutating[obj.Clone] = true
	}
	return nil
}

func (o *groupEmitter) emitValue(typ string, obj objectBinding) error {
	g, pkg, stub := o.g, o.pkg, o.stub
	name := scriptType(obj, typ)
	if err := g.claim(methodKey(pkg.Path(), name, "XgoNative")); err != nil {
		return err
	}
	sym := "XgoValue" + typ
	plan := stub.nativeValues[name]
	if plan != nil {
		sym = plan.Prefix + "XgoNative"
		plan.Methods = append(plan.Methods, ixgo2.NativeMethod{Name: "XgoNative"})
	} else {
		fmt.Fprintf(stub, "\nfunc (p %s) XgoNative() any { return %s(p.native) }", name, sym)
	}
	key, err := g.claimGenerated(pkg, sym)
	if err != nil {
		return err
	}
	fmt.Fprintf(stub, "\nfunc XgoWrap%s(v any) %s { return %s{native: v} }", name, name, name)
	vo, _ := o.valueObjectResult(pkg.Scope().Lookup(typ).Type())
	if o.classes != nil && o.classes.path == pkg.Path() && obj.Resolve == "" {
		pack, unpack := "nil", "nil"
		if obj.Payload != "" {
			pack, unpack = vo.packer, vo.resolver(g)
		}
		wrapped := fmt.Sprintf("ixgo2.WrappedType[%s.%s](%s,%s)", g.importAlias(pkg), typ, pack, unpack)
		if plan != nil {
			plan.wrapped = wrapped
		} else {
			fmt.Fprintf(&g.calls, "%q:%s,\n", symbolKey(pkg, name), wrapped)
		}
	}
	var getter string
	if obj.Payload == "" && obj.Resolve == "" {
		// The script already holds a boxed T. Reuse it after checking the
		// dynamic type. Nil and invalid inputs still use the standard resolver.
		g.handle = true
		if !g.seen["native-getter"] {
			g.seen["native-getter"] = true
			g.wrappers.WriteString(`
func ixgenNative[T any](f ixgo2.CallFrame) {
 v := f.Any(0)
 if _, ok := v.(T); !ok { v = ixgenHandle[T](v) }
 f.SetAny(0,v)
}
`)
		}
		getter = fmt.Sprintf("ixgenNative[%s.%s]", g.importAlias(pkg), typ)
	} else {
		getter = fmt.Sprintf("func(f ixgo2.CallFrame){f.SetAny(0, %s(f.Any(0)))}", vo.resolver(g))
	}
	fmt.Fprintf(&g.calls, "%q:ixgo2.HostFunc[func(any) any](%s),\n", key, getter)
	if obj.Payload != "" {
		unwrap := "Xgo" + obj.Payload
		if _, err := g.claimGenerated(pkg, unwrap); err != nil {
			return err
		}
		fmt.Fprintf(stub, "\nfunc %s(v any) any { if x,ok:=v.(%s);ok{return x.native};return v }", unwrap, name)
		// Ordinary results travel unboxed. Retaining the outer wrapper when
		// a payload is itself a T avoids dropping a layer on reconstruction.
		fmt.Fprintf(&g.wrappers, `
func %[1]s(ixgenValue %[2]s) any {
 ixgenPayload := ixgenValue.%[3]s()
 if _, nested := ixgenPayload.(%[2]s); nested {return ixgenValue}
 return ixgenPayload
}
`, vo.packer, g.importAlias(pkg)+"."+typ, obj.Payload)
	}
	if obj.Clone != "" {
		if err := g.claim(methodKey(pkg.Path(), name, "XgoClone")); err != nil {
			return err
		}
		fmt.Fprintf(stub, "\nfunc (p *%s) XgoClone() { p.%s(p) }", name, obj.Clone)
	}
	if obj.Watch {
		if err := g.claim(methodKey(pkg.Path(), name, "XgoPtr")); err != nil {
			return err
		}
		watch := "XgoScalar"
		if obj.Payload != "" {
			if err := g.emitScalarPointer(pkg); err != nil {
				return err
			}
		} else {
			watch = "XgoWatch" + typ
			key, err := g.claimGenerated(pkg, watch)
			if err != nil {
				return err
			}
			fmt.Fprintf(&g.calls, `%q:ixgo2.HostFunc[func(any) any](func(f ixgo2.CallFrame){
 if p:=ixgo2.WatchValue[%s.%s](f,0); p!=nil {f.SetAny(0,p)} else {f.SetAny(0,nil)}
}),
`, key, g.importAlias(pkg), typ)
		}
		fmt.Fprintf(stub, "\nfunc (p *%s) XgoPtr() any { return %s(&p.native) }", name, watch)
	}
	return nil
}

// Raw payloads and ordinary scalar fields share the same host binding.
func (g *generator) emitScalarPointer(pkg *types.Package) error {
	marker := "scalar-pointer:" + pkg.Path()
	if g.seen[marker] {
		return nil
	}
	key, err := g.claimGenerated(pkg, "XgoScalar")
	if err != nil {
		return err
	}
	g.seen[marker] = true
	fmt.Fprintf(&g.calls, "%q:ixgo2.HostFunc[func(any) any](func(f ixgo2.CallFrame){ f.SetAny(0, f.ScalarPointer(0)) }),\n", key)
	return nil
}

func (v valueObject) pack(expr string) string {
	if v.packer != "" {
		return v.packer + "(" + expr + ")"
	}
	return expr
}

// Use the defining package's conversion even for aliases and pointer
// parameters in another package.
func (v valueObject) resolver(g *generator) string {
	if v.packer != "" {
		return g.importAlias(v.pkg) + ".New" + v.name
	}
	if v.resolve != "" {
		return v.resolve
	}
	g.handle = true
	return fmt.Sprintf("ixgenHandle[%s.%s]", g.importAlias(v.pkg), v.name)
}

func hasParameterType(params *types.Tuple, t types.Type) bool {
	for p := range params.Variables() {
		if types.Identical(p.Type(), t) {
			return true
		}
	}
	return false
}

func (g *generator) valuePointer(v valueObject, index int, param, decl string) methodArgument {
	key := methodKey(v.pkg.Path(), v.scriptType, "XgoAddress")
	if !g.seen[key] {
		g.seen[key] = true
		fmt.Fprintf(g.stubs[v.pkg.Path()], "\nfunc (p *%s) XgoAddress() any {if p==nil{return nil};return &p.native}", v.scriptType)
	}
	pack := v.packer
	if pack == "" {
		pack = "nil"
	}
	read := fmt.Sprintf("ixgo2.ValuePointer(f,%d,%s,%s)", index, v.resolver(g), pack)
	return methodArgument{decl: "*" + decl, slot: "any", pass: param + ".XgoAddress()", read: read}
}

// A value plan describes the payload operations shared by the script
// compiler. The player keeps only the wrapped type and actual adapters.
type valuePlan struct {
	ixgo2.NativeValueType
	wrapped string
}

func (r methodResults) nativeResult(stub *scriptPackage, writeback bool) (string, bool) {
	visible := r.slots
	if writeback {
		visible = visible[:len(visible)-1]
	}
	if r.decl == resultList(visible) {
		return "", true
	}
	name := r.packed.scriptType
	return name, stub.nativeValues[name] != nil && len(visible) == 1 && visible[0] == "any"
}

func (v *valuePlan) write(src *bytes.Buffer) {
	fmt.Fprintf(src, "ixgo2.NativeValueType{Prefix:%q,Methods:[]ixgo2.NativeMethod{\n", v.Prefix)
	for _, m := range v.Methods {
		fmt.Fprintf(src, "{Name:%q,", m.Name)
		if m.Pointer {
			fmt.Fprint(src, "Pointer:true,")
		}
		if m.Writeback {
			fmt.Fprint(src, "Writeback:true,")
		}
		if m.Unwrap != "" {
			fmt.Fprintf(src, "Unwrap:%q,", m.Unwrap)
		}
		if m.Result != "" {
			fmt.Fprintf(src, "Result:%q,", m.Result)
		}
		fmt.Fprintln(src, "},")
	}
	fmt.Fprint(src, "}}")
}
