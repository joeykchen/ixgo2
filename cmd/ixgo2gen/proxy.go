package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"path"
	"slices"
	"strings"

	"golang.org/x/tools/go/types/typeutil"
)

type receiver struct {
	name     string
	methods  []string
	explicit map[string]bool
	mutating map[string]bool
	set      *types.MethodSet
}

type groupEmitter struct {
	classes       *classExport
	extraPackage  bool
	unwrapPkg     *types.Package
	api           *strings.Builder // public declarations for standalone registration
	receivers     []receiver
	records       typeutil.Map // parameter type to *recordBinding
	g             *generator
	pkg           *types.Package
	stub          *scriptPackage
	group         packageBindings
	used          map[string]bool
	aliases       map[types.Type]types.Type
	excluded      map[string]bool
	explicitNames map[string]bool
	explicitLits  map[string]bool
	autoEmitted   bool
}

func (o *groupEmitter) classWork() string {
	if o.classes != nil {
		return o.classes.work
	}
	return ""
}

func (o *groupEmitter) ensureStub() (*scriptPackage, error) {
	if o.stub == nil {
		stub, err := o.g.sourcePackage(o.pkg)
		if err != nil {
			return nil, err
		}
		o.stub = stub
	}
	return o.stub, nil
}

func (o *groupEmitter) receiverMethods(name string, external bool) (*types.MethodSet, error) {
	key := o.pkg.Path() + "." + name
	if err := o.g.claim(key); err != nil {
		return nil, err
	}
	if o.g.isBuiltin(o.pkg, name) {
		return nil, fmt.Errorf("%s: already provided by ixgo2", key)
	}
	obj, err := receiverType(o.pkg, name)
	if err != nil {
		return nil, err
	}
	t := obj.Type()
	if external {
		binding := o.group.Objects[name]
		if script := binding.ScriptType; script != "" && (!validPackageName(script) || reservedName(script)) {
			return nil, fmt.Errorf("%s: invalid script_type %q", key, script)
		}
		if binding.Value {
			unaliased := types.Unalias(t)
			if nonGenericStruct(unaliased) == nil {
				return nil, fmt.Errorf("%s: expected a non-generic struct", key)
			}
			return types.NewMethodSet(types.NewPointer(unaliased)), nil
		}
		if iface, ok := t.Underlying().(*types.Interface); ok {
			if !iface.IsMethodSet() {
				return nil, fmt.Errorf("%s: constraint interface cannot be used as a receiver", key)
			}
			return types.NewMethodSet(t), nil
		}
	}
	if obj.IsAlias() {
		return nil, fmt.Errorf("%s: expected an exported defined type", key)
	}
	if _, ok := t.Underlying().(*types.Struct); !ok {
		return nil, fmt.Errorf("%s: expected a non-generic struct", key)
	}
	return types.NewMethodSet(types.NewPointer(t)), nil
}

// A proxy owns a zero-value instance. An object uses an attached host handle.
func (o *groupEmitter) prepareReceivers() error {
	g, pkg, group := o.g, o.pkg, o.group
	o.stub = g.stubs[pkg.Path()]
	if len(group.Objects) == 0 && len(group.Names) == 0 && !group.Auto && group.UnwrapAny {
		return fmt.Errorf("%s: argument conversions require objects or names", pkg.Path())
	}
	if err := o.preparePackageFilters(); err != nil {
		return err
	}
	if len(group.ProxyTypes)+len(group.Objects)+len(group.Handles)+len(group.Records)+len(group.Scalars)+len(group.Aliases)+len(group.SourceFiles) == 0 && group.Unwrap == "" && pkg.Name() == path.Base(pkg.Path()) {
		return nil
	}
	stub, err := o.ensureStub()
	if err != nil {
		return err
	}
	names := slices.AppendSeq(slices.Collect(maps.Keys(group.ProxyTypes)), maps.Keys(group.Objects))
	slices.Sort(names)
	for _, name := range names {
		obj, external := group.Objects[name]
		methods, err := o.receiverMethods(name, external)
		if err != nil {
			return err
		}
		if !external {
			obj.Methods = group.ProxyTypes[name]
		}
		selected, explicit, err := selectMethods(obj, pkg, methods, external && group.Auto)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", pkg.Path(), name, err)
		}
		inherited, concrete := o.classes.methodOverrides(name)
		if len(inherited) != 0 {
			selected = slices.DeleteFunc(slices.Clone(selected), func(method string) bool {
				return !explicit[method] && slices.Contains(inherited, method)
			})
		}
		var mutating map[string]bool
		if len(obj.Mutating) != 0 {
			expandedMut, err := expand(obj.Mutating, func() []string { return selected })
			if err != nil {
				return fmt.Errorf("%s.%s: mutating: %w", pkg.Path(), name, err)
			}
			mutating = make(map[string]bool, len(expandedMut))
			for _, m := range expandedMut {
				if !slices.Contains(selected, m) {
					return fmt.Errorf("%s.%s: mutating method %q is not selected", pkg.Path(), name, m)
				}
				mutating[m] = true
			}
		}
		// Filter a private list. Handle declarations only see the interface methods.
		r := receiver{name, slices.Concat(selected, concrete), explicit, mutating, methods}
		if len(concrete) != 0 {
			slices.Sort(r.methods)
		}
		if obj.Payload != "" || obj.Watch || obj.Clone != "" {
			if err := o.prepareValue(&r, obj); err != nil {
				return fmt.Errorf("%s.%s: %w", pkg.Path(), name, err)
			}
		}
		o.receivers = append(o.receivers, r)
		if !external {
			continue
		}
		for _, method := range slices.Sorted(maps.Keys(obj.Symbols)) {
			sym := obj.Symbols[method]
			if !slices.Contains(selected, method) || !token.IsIdentifier(sym) || !token.IsExported(sym) || reservedName(sym) {
				return fmt.Errorf("%s.%s: invalid symbol %q for method %q", pkg.Path(), name, sym, method)
			}
		}

		if obj.Storage != nil {
			if err := o.declareStorage(name, obj); err != nil {
				return fmt.Errorf("%s.%s: storage: %w", pkg.Path(), name, err)
			}
		}
		if obj.HandleMethods != nil {
			if err := o.declareHandle(name, obj, selected); err != nil {
				return fmt.Errorf("%s.%s: %w", pkg.Path(), name, err)
			}
		}
		// Multiple grants can share a receiver, but only one can supply its value.
		script := scriptType(obj, name)
		owner := stub.owners[script]
		if obj.Value {
			if owner != "" {
				return fmt.Errorf("%s.%s: script type %s already wraps value %s", pkg.Path(), name, script, owner)
			}
			owner = name
			if g.values == nil {
				g.values = make(map[types.Type]valueObject)
			}
			t := types.Unalias(pkg.Scope().Lookup(name).Type())
			if prev, ok := g.values[t]; ok {
				switch {
				case prev.packer != "" || obj.Payload != "":
					return fmt.Errorf("%s.%s: payload type already bound as %s.%s, use aliases", pkg.Path(), name, prev.pkg.Path(), prev.name)
				case prev.resolve != obj.Resolve:
					return fmt.Errorf("%s.%s: conflicting resolver for %s.%s (%q vs %q), use aliases", pkg.Path(), name, prev.pkg.Path(), prev.name, obj.Resolve, prev.resolve)
				}
			}
			vo := valueObject{
				pkg:        pkg,
				name:       name,
				scriptType: script,
				resolve:    obj.Resolve,
			}
			if obj.Payload != "" {
				vo.packer = fmt.Sprintf("ixgenPack%d", len(g.values))
			}
			g.values[t] = vo
			if o.classes != nil && o.classes.path == pkg.Path() && obj.Resolve == "" && !stub.hasType(script) {
				if stub.nativeValues == nil {
					stub.nativeValues = make(map[string]*valuePlan)
				}
				plan := new(valuePlan)
				plan.Prefix = "Xgo" + name
				stub.nativeValues[script] = plan
				stub.decls[script] = token.TYPE
			}
		}
		stub.owners[script] = owner
		if obj.Resolve == "" && obj.ScriptType == "" && !obj.Value && !types.IsInterface(pkg.Scope().Lookup(name).Type()) {
			stub.direct[name] = explicitNames(selected)
		}
	}
	if name := o.classWork(); name != "" && !stub.hasType(name) {
		// A work interface with only entry points and callbacks can still
		// cross a callback boundary as a handle.
		stub.declareInterface(name, scriptInterface{handle: true})
		if !slices.Contains(o.group.Handles, name) {
			o.group.Handles = append(slices.Clip(o.group.Handles), name)
		}
	}
	return nil
}

// Dropping a method can invalidate interface results in other groups.
// Settle the grants before emitting any wrappers, in either group order.
func filterMethods(groups ...*groupEmitter) {
	for changed := true; changed; {
		changed = false
		for _, o := range groups {
			for i := range o.receivers {
				if o.pruneMethods(&o.receivers[i]) {
					changed = true
				}
			}
		}
	}
}

func (o *groupEmitter) pruneMethods(r *receiver) bool {
	obj, external := o.group.Objects[r.name]
	if !external || !(obj.SkipUnsupported || o.group.Auto || o.group.SkipUnsupported) {
		return false
	}
	grants := o.stub.direct[r.name]
	before := len(grants)
	r.methods = slices.DeleteFunc(r.methods, func(method string) bool {
		if r.explicit[method] || obj.Symbols[method] != "" {
			return false
		}
		sel := r.set.Lookup(nil, method)
		if sel == nil || !sel.Obj().Exported() {
			return false
		}
		err := o.checkSignature(r.name, method, sel.Type().(*types.Signature))
		if err == nil {
			return false
		}
		o.g.skipped.report(o.pkg.Path(), r.name, sel.Obj(), err)
		delete(grants, method)
		return true
	})
	return len(grants) != before
}

func (o *groupEmitter) emitMethods() error {
	for _, r := range o.receivers {
		obj, external := o.group.Objects[r.name]
		name := scriptType(obj, r.name)
		if value := o.stub.owners[name]; value != "" && (!external || obj.Storage != nil) {
			return fmt.Errorf("%s.%s: receiver storage conflicts with value %s", o.pkg.Path(), name, value)
		}
		if external {
			if o.stub.interfaces[name].handle {
				return fmt.Errorf("%s.%s: a handle interface cannot be a script receiver", o.pkg.Path(), name)
			}
			o.stub.objectType(name)
			if obj.Value {
				if err := o.emitValue(r.name, obj); err != nil {
					return err
				}
			}
		} else {
			o.g.proxy = true
			fmt.Fprintf(o.stub, "\ntype %s struct{native any `ixgo2:\"handle\"`}", r.name)
		}
		for _, method := range r.methods {
			sel := r.set.Lookup(nil, method)
			if err := o.emit(r.name, method, sel, external, r.mutating[method]); err != nil {
				return err
			}
		}
	}
	return nil
}

func methodKey(path, receiver, name string) string {
	return path + ".(*" + receiver + ")." + name
}

func (o *groupEmitter) emit(name, method string, sel *types.Selection, external, mutating bool) error {
	key := methodKey(o.pkg.Path(), scriptType(o.group.Objects[name], name), method)
	if err := o.g.claim(key); err != nil {
		return err
	}
	if sel == nil || !sel.Obj().Exported() {
		return fmt.Errorf("%s: unknown exported method", key)
	}
	if !external {
		decl := sel.Obj().(*types.Func).Signature().Recv()
		if _, ptr := decl.Type().(*types.Pointer); !ptr || len(sel.Index()) != 1 {
			return fmt.Errorf("%s: expected a declared pointer receiver", key)
		}
	}
	sig := sel.Type().(*types.Signature)
	if !external && (sig.Variadic() || sig.Results().Len() > 1) {
		return fmt.Errorf("%s: expected fixed arguments and at most one result", key)
	}
	var err error
	if external {
		err = o.emitCall(name, sel.Obj().(*types.Func), sig, mutating)
	} else {
		err = o.emitProxy(key, name, method, sig)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func (o *groupEmitter) emitProxy(key, name, method string, sig *types.Signature) error {
	target := o.g.importAlias(o.pkg) + "." + name
	params := make([]string, sig.Params().Len())
	args := make([]string, len(params))
	for i := range params {
		t := sig.Params().At(i).Type()
		slot := describeSlot(t)
		if !slot.proxy() {
			return fmt.Errorf("unsupported parameter %d of type %s", i+1, t)
		}
		params[i] = slot.name
		args[i] = slot.unbox(fmt.Sprintf("c.Arg(%d)", i))
	}
	result := ""
	call := fmt.Sprintf("ixgenReceiver[%s](c).%s(%s)", target, method, strings.Join(args, ","))
	body := call + "\nreturn ixgo2.Value{}"
	if sig.Results().Len() == 1 {
		t := sig.Results().At(0).Type()
		slot := describeSlot(t)
		if !slot.proxy() {
			return fmt.Errorf("unsupported result of type %s", t)
		}
		result = " " + slot.name
		body = "return ixgo2." + slot.box + "(" + call + ")"
	}
	fmt.Fprintf(o.stub, "\nfunc (*%s) %s(%s)%s", name, method, strings.Join(params, ","), result)
	fmt.Fprintf(&o.g.calls, "%q: ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {\n%s\n}),\n", key, body)
	return nil
}

func (s slotType) proxy() bool { return s.basic != nil || s.box == "SliceValue" }

const proxyReceiver = `
func ixgenReceiver[T any](c ixgo2.MethodCall) *T {
 if c.Nil() {return nil}
 if obj := c.Handle(); obj != nil {return obj.(*T)}
 obj := new(T)
 c.SetHandle(obj)
 return obj
}
`
