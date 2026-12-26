package main

import (
	"cmp"
	"fmt"
	"go/types"
	"strings"
)

const callbackPrefix = "ixgenCallback"

// Discovery passes no qualifier so rejected signatures never add imports.
func (o *groupEmitter) callbackType(t types.Type, qualify types.Qualifier) (string, slotType) {
	t, slot := o.resolve(t)
	if !slot.converts(t) {
		return slot.name, slot
	}
	if native := o.scalarConversion(t, qualify); native != "" {
		return native, slot
	}
	return "", slotType{}
}

func (o *groupEmitter) callbackSlot(t types.Type) slotType {
	_, slot := o.callbackType(t, nil)
	return slot
}

// Check the script-facing contract without allocating import aliases or
// marking an input used. Discovery may still reject another parameter.
func (o *groupEmitter) callbackInput(t types.Type) (local, resolver string, err error) {
	if len(o.group.CallbackInputs) == 0 {
		return "", "", nil
	}
	local = types.TypeString(t, types.RelativeTo(o.pkg))
	resolver = o.group.CallbackInputs[local]
	if resolver == "" {
		return "", "", nil
	}
	obj, ok := o.pkg.Scope().Lookup(local).(*types.TypeName)
	if !ok || !obj.Exported() || !types.IsInterface(t) || o.stub == nil || !o.stub.hasType(local) {
		return "", "", fmt.Errorf("callback input %s requires an exported local interface declared by handle_methods or script sources", local)
	}
	return local, resolver, nil
}

func (o *groupEmitter) supportsCallback(sig *types.Signature) bool {
	for param := range sig.Params().Variables() {
		t := param.Type()
		_, resolver, err := o.callbackInput(t)
		if err != nil || resolver == "" && o.callbackSlot(t).name == "" {
			return false
		}
	}
	for result := range sig.Results().Variables() {
		if o.callbackSlot(result.Type()).name == "" {
			return false
		}
	}
	return true
}

// Resolver names must not shadow callback locals.
func validCallbackResolver(name string) bool {
	if !validResolver(name) || name == "call" {
		return false
	}
	return len(name) < 2 || name[0] != 'a' || strings.Trim(name[1:], "0123456789") != ""
}

func (g *generator) callbackWrapper(sig *types.Signature) (string, error) {
	return (&groupEmitter{g: g}).emitCallback(sig, nil)
}

func (o *groupEmitter) callbackArgument(sig *types.Signature, index int, param string) (methodArgument, error) {
	arg := methodArgument{pass: param}
	wrapper, err := o.emitCallback(sig, &arg)
	if err != nil {
		return methodArgument{}, err
	}
	arg.read = fmt.Sprintf("%s(f.Callback(%d))", wrapper, index)
	return arg, nil
}

// Only the HostCallback is retained, never the frame from which it was
// obtained. The same native signature may use different script scalars.
func (o *groupEmitter) emitCallback(sig *types.Signature, binding *methodArgument) (string, error) {
	g := o.g
	params := make([]string, sig.Params().Len())
	slots := make([]string, len(params))
	args := make([]string, len(params))
	var mapped []string
	for i := range params {
		t := sig.Params().At(i).Type()
		arg := fmt.Sprintf("a%d", i)
		local, resolver, err := o.callbackInput(t)
		if err != nil {
			return "", err
		}
		if resolver != "" {
			if mapped == nil {
				mapped = make([]string, len(params))
			}
			mapped[i] = local
			o.used["callback:"+local] = true
			o.used[local] = true
			params[i], slots[i] = arg+" "+g.importAlias(o.pkg)+"."+local, "any"
			args[i] = "ixgo2.Any(" + resolver + "(" + arg + "))"
			continue
		}
		native, slot := o.callbackType(t, g.importAlias)
		script := slot.name
		if script == "" {
			return "", fmt.Errorf("unsupported argument %d of type %s", i+1, t)
		}
		if sig.Variadic() && i == len(params)-1 {
			native = "..." + strings.TrimPrefix(native, "[]")
			script = "..." + strings.TrimPrefix(script, "[]")
		}
		params[i], slots[i] = arg+" "+native, script
		value := arg
		if native != script {
			value = script + "(" + arg + ")"
		}
		if slot.box == "ArrayValue" {
			value += "[:]"
		}
		args[i] = "ixgo2." + slot.box + "(" + value + ")"
	}
	results := make([]string, sig.Results().Len())
	returns := make([]string, len(results))
	values := make([]string, len(results))
	var unpack strings.Builder
	for i := range results {
		t := sig.Results().At(i).Type()
		native, slot := o.callbackType(t, g.importAlias)
		script := slot.name
		if script == "" {
			return "", fmt.Errorf("unsupported result %d of type %s", i+1, t)
		}
		results[i], returns[i] = native, script
		if slot.box == "Error" || slot.box == "SliceValue" {
			// A nil error has no dynamic type. A typed nil slice stays nil.
			values[i] = fmt.Sprintf("r%d", i)
			fmt.Fprintf(&unpack, "var r%d %s\nif v:=out[%d].Interface(); v!=nil {r%d=v.(%s)}\n", i, native, i, i, native)
			continue
		}
		values[i] = slot.unbox(fmt.Sprintf("out[%d]", i))
		if native != script {
			values[i] = native + "(" + values[i] + ")"
		}
	}
	shape := "func(" + strings.Join(params, ", ") + ")"
	result := ""
	if len(results) > 0 {
		shape += "(" + strings.Join(results, ", ") + ")"
		result = "(" + strings.Join(returns, ", ") + ")"
	}
	script := "func(" + strings.Join(slots, ", ") + ")" + result
	call := strings.Join(args, ", ")
	name, fresh := g.wrapperName(callbackPrefix, shape+"="+script+"="+call)
	if binding != nil {
		binding.decl, binding.slot = script, script
		if mapped != nil {
			adaptCallback(o.stub, binding, name, mapped, slots, result, fresh)
		}
	}
	if !fresh {
		return name, nil
	}
	fmt.Fprintf(&g.wrappers, "\nfunc %s(call ixgo2.HostCallback) %s {\nif call == nil {return nil}\nreturn %s {\n", name, shape, shape)
	if len(results) > 0 {
		g.wrappers.WriteString("out := ")
	}
	fmt.Fprintf(&g.wrappers, "call(%s)\n", call)
	if len(results) > 0 {
		fmt.Fprintf(&g.wrappers, "%sreturn %s\n", unpack.String(), strings.Join(values, ", "))
	}
	g.wrappers.WriteString("}\n}\n")
	return name, nil
}

func (g *generator) wrapperName(prefix, key string) (name string, fresh bool) {
	if name := g.callbacks[key]; name != "" {
		return name, false
	}
	if g.callbacks == nil {
		g.callbacks = make(map[string]string)
	}
	name = fmt.Sprintf("%s%d", prefix, len(g.callbacks))
	g.callbacks[key] = name
	return name, true
}

func (o *groupEmitter) sliceArgument(t *types.Slice, index int, param string) (methodArgument, error) {
	native, slot := o.callbackType(t.Elem(), o.g.importAlias)
	script := slot.name
	slice := slot.slice()
	if slice.name == "" {
		return methodArgument{}, fmt.Errorf("unsupported slice type %s", t)
	}
	read := slice.read(index)
	if script != native {
		// A converted slice cannot alias the VM's differently typed storage.
		name, fresh := o.g.wrapperName("ixgenSlice", "[]"+script+"->"+native)
		if fresh {
			fmt.Fprintf(&o.g.wrappers, "\nfunc %s(src []%s) []%s {if src==nil{return nil};dst:=make([]%s,len(src)); for i,v:=range src{dst[i]=%s(v)};return dst}\n", name, script, native, native, native)
		}
		read = name + "(" + read + ")"
	}
	return methodArgument{decl: slice.name, slot: slice.name, pass: param, read: read}, nil
}

// Restore only the explicitly mapped script interfaces. The host resolver
// returns the original script instance, so callbacks preserve its identity.
func adaptCallback(stub *scriptPackage, arg *methodArgument, name string, public, slots []string, result string, fresh bool) {
	for i := range public {
		public[i] = cmp.Or(public[i], slots[i])
	}
	arg.decl = "func(" + strings.Join(public, ",") + ")" + result
	arg.pass = name + "(" + arg.pass + ")"
	if !fresh {
		return
	}

	var restore strings.Builder
	params, values := make([]string, len(slots)), make([]string, len(slots))
	for i, slot := range slots {
		v := fmt.Sprintf("a%d", i)
		params[i], values[i] = v+" "+slot, v
		if target := public[i]; target != slot {
			values[i] = fmt.Sprintf("v%d", i)
			fmt.Fprintf(&restore, "var %[1]s %[2]s\nif %[3]s!=nil{%[1]s=%[3]s.(%[2]s)}\n", values[i], target, v)
		} else if strings.HasPrefix(slot, "...") {
			values[i] += "..."
		}
	}
	ret := ""
	if result != "" {
		ret = "return "
	}
	fmt.Fprintf(stub, "\nfunc %s(fn %s) %s {if fn==nil{return nil};return func(%s)%s{%s%sfn(%s)}}\n",
		name, arg.decl, arg.slot, strings.Join(params, ","), result, restore.String(), ret, strings.Join(values, ","))
}
