package main

import (
	"fmt"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"

	"github.com/goplus/mod/modfile"
	"github.com/goplus/xgo/cl/outline"
	"github.com/joeykchen/ixgo2/xgo"
	gomod "golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// A project has two sets of types. Script classes embed the declared bases,
// while the native launcher takes a root and a variadic work interface.
type classExport struct {
	rootInherited, workInherited    []string // methods supplied by the launcher or another receiver
	concrete                        []string // discovered methods outside the public work interface
	path, root, base, work, wrapper string
	entry, pattern                  string
	project                         *types.Interface
	dir, importPath                 string
	source                          []byte
	views                           map[string][]string
	prefix                          string
	peer                            bool
	exits                           []classExit
}

// Resolve the import before generating any files. The output package may not
// exist yet and cannot be passed to go list on the first run.
func (exports exportFiles) packagePath(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	parent, err := findParent(abs, "go.mod")
	if err != nil {
		return "", err
	}
	if parent == "" {
		return "", fmt.Errorf("no go.mod above %s", dir)
	}
	data, err := fs.ReadFile(exports.DirFS(parent), "go.mod")
	if err != nil {
		return "", err
	}
	mod := gomod.ModulePath(data)
	rel, err := filepath.Rel(parent, abs)
	if mod == "" || err != nil {
		return "", fmt.Errorf("invalid module for %s", dir)
	}
	p := path.Join(mod, filepath.ToSlash(rel))
	return p, module.CheckImportPath(p)
}

func (m *manifest) discoverClasses(mod *modfile.File, out, dir, hooks string, exports exportFiles) error {
	if len(mod.Projects) != 1 || len(mod.Projects[0].Works) != 1 || mod.Projects[0].Class == "" {
		if dir == "" && hooks == "" {
			return nil
		}
		return fmt.Errorf("-classpkg requires one project and one work base in %s", mod.Syntax.Name)
	}
	p := mod.Projects[0]
	pkg, err := exports.Import(p.PkgPaths[0])
	if err != nil {
		return err
	}
	c, err := newClassExport(pkg, p.Class, p.Works[0].Class, hooks)
	if err != nil {
		if dir == "" && hooks == "" {
			return nil
		}
		return err
	}
	if m.Lifecycle != nil {
		return fmt.Errorf("-classpkg supplies lifecycle, remove the explicit lifecycle")
	}
	if dir == "" {
		dir = filepath.Join(out, "dyn"+pkg.Name())
	}
	dir = filepath.Clean(dir)
	bridge, err := exports.packagePath(dir)
	if err != nil {
		return err
	}
	host, err := exports.packagePath(out)
	if err != nil {
		return err
	}
	if bridge == pkg.Path() || bridge == host || host == pkg.Path() {
		return fmt.Errorf("framework, host and -classpkg require separate packages")
	}
	c.dir, c.importPath = dir, bridge
	c.entry, c.pattern = "main"+p.Ext, p.FullExt
	// A shared extension reserves the main file for the project.
	if p.Flat || p.Ext == p.Works[0].Ext {
		c.pattern = c.entry
	}
	c.source, err = c.generateDynamic(pkg, path.Base(bridge))
	if err != nil {
		return err
	}
	m.classes = c
	m.projects = map[string][]string{pkg.Path(): {c.root}}
	return nil
}

// Shared source can require native interface handles and optional work methods.
func (m *manifest) prepareClasses(mod *modfile.File, exports exportFiles, discover bool) error {
	c := m.classes
	if c == nil {
		return nil
	}
	pkg, err := exports.Import(c.path)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(m.Bindings, func(g packageBindings) bool { return g.Path == pkg.Path() })
	if idx < 0 {
		idx = len(m.Bindings)
		m.Bindings = append(m.Bindings, packageBindings{Path: pkg.Path()})
	}
	group := &m.Bindings[idx]
	if discover {
		probe := newGenerator()
		if err := probe.addSources(pkg, *group, nil, exports.Index); err != nil {
			return err
		}
		c.inferValues(pkg, group, exports, probe.stubs[pkg.Path()])
	}
	if err := c.inferHandles(pkg, group, m.localCalls[pkg.Path()]); err != nil {
		return err
	}
	if err := c.prepare(m, pkg, group); err != nil {
		return err
	}
	if discover {
		c.inferWorkMethods(pkg, group, m.assertions)
	}
	if group.Unwrap != "" {
		for path, plan := range m.plans {
			if path != pkg.Path() && plan.extra {
				plan.unwrapPkg, plan.unwrap = pkg, group.Unwrap
			}
		}
	}
	m.Lifecycle.WorkArgs = !mod.Projects[0].Works[0].Embedded
	return nil
}

func (c *classExport) methodOverrides(name string) (inherited, concrete []string) {
	if c != nil {
		switch name {
		case c.root:
			return c.rootInherited, nil
		case c.base:
			return c.workInherited, c.concrete
		}
	}
	return nil, nil
}

// Work classes embed the concrete base. Keep its XGo overloads and optional
// capabilities used by shared source separate from the launcher contract.
func (c *classExport) inferWorkMethods(pkg *types.Package, group *packageBindings, assertions []interfaceAssertion) {
	work := group.Objects[c.base]
	if work.Interface == "" {
		return // a marker interface already selects the whole base
	}
	contract := pkg.Scope().Lookup(work.Interface).Type()
	base := types.NewPointer(pkg.Scope().Lookup(c.base).Type())
	optional := make(map[string]bool)
	for _, a := range assertions {
		if types.Implements(contract, a.from) && types.Implements(base, a.to) {
			for method := range a.to.Methods() {
				optional[method.Name()] = true
			}
		}
	}
	required := types.NewMethodSet(contract)
	for method, fn := range exportedMethods(types.NewMethodSet(base)) {
		if len(method.Index()) != 1 || required.Lookup(nil, fn.Name()) != nil {
			continue
		}
		if _, _, overload := outline.CheckOverload(fn); overload || optional[fn.Name()] {
			c.concrete = append(c.concrete, fn.Name())
		}
	}
}

func (c *classExport) prepare(m *manifest, pkg *types.Package, group *packageBindings) error {
	qualify := func(s string) string { return pkg.Name() + "." + s }
	l := &xgo.ClassLifecycle{
		New: qualify("XgoNew"), Lookup: qualify("XgoLookup"),
		Register: qualify("XgoRegister"), Factory: "XgoNew" + c.root,
		Launch: qualify("XgoLaunch"),
	}
	m.Lifecycle = l
	group.Auto = true
	group.UnwrapAny = true
	if group.Objects == nil {
		group.Objects = make(map[string]objectBinding)
	}
	root, work := group.Objects[c.root], group.Objects[c.base]
	if root.Storage != nil || root.Resolve != "" || work.Storage != nil || work.Resolve != "" {
		return fmt.Errorf("-classpkg supplies storage and resolvers for %s and %s", c.root, c.base)
	}
	root.Resolve = "resolveProject"
	c.rootInherited, c.workInherited, c.concrete = nil, nil, nil
	c.views = make(map[string][]string)
	root.Storage = &objectStorage{Init: "XgoNew", Shared: make(map[string]string)}
	// The launcher calls its project interface itself. Do not expose those
	// entry points as ordinary commands in the script.
	baseMethods := types.NewMethodSet(types.NewPointer(pkg.Scope().Lookup(c.root).Type()))
	for m := range c.project.Methods() {
		name := m.Name()
		if m.Exported() && baseMethods.Lookup(nil, name) != nil && !slices.Contains(root.Methods, name) {
			c.rootInherited = append(c.rootInherited, name)
		}
	}
	work.Resolve = "resolveWork"
	work.Storage = &objectStorage{Init: "XgoMakeWork"}
	if c.prefix != "" {
		l.CloneFlag = "XgoCloneInstance"
		l.Group = qualify("XgoGroup")
		l.Fields = &xgo.ClassFields{Scalar: qualify("XgoScalar"), Named: make(map[string]xgo.ClassField)}
		work.Storage.Attach = []attachField{{Name: l.CloneFlag, Type: "bool"}}
	}
	// Export interface fields as live views, e.g. a service the framework
	// installs only when it starts. The handle remains the owner.
	st := pkg.Scope().Lookup(c.root).Type().Underlying().(*types.Struct)
	for f := range st.Fields() {
		if !f.Exported() || f.Embedded() {
			continue
		}
		typ := types.TypeString(f.Type(), types.RelativeTo(pkg))
		iface, ok := f.Type().Underlying().(*types.Interface)
		if !ok || iface.Empty() || !validPackageName(typ) || !token.IsExported(typ) || typ == c.work {
			continue
		}
		if _, ok := group.Objects[typ]; ok {
			continue
		}
		c.views[typ] = append(c.views[typ], f.Name())
		root.Storage.Shared[f.Name()] = typ
	}
	for typ := range c.views {
		group.Objects[typ] = objectBinding{Resolve: "resolveView" + typ, Storage: &objectStorage{}}
	}
	if c.work != "" {
		if err := c.prepareMethods(pkg, group, &root, &work); err != nil {
			return err
		}
	}
	group.Objects[c.root], group.Objects[c.base] = root, work
	for _, name := range slices.Sorted(maps.Keys(group.Objects)) {
		obj := group.Objects[name]
		if !obj.Value && obj.Payload == "" && obj.Clone == "" {
			continue
		}
		n, err := receiverType(pkg, name)
		if err != nil {
			return err
		}
		obj.Value = true
		if c.prefix != "" {
			obj.Watch = true
			field := xgo.ClassField{Pointer: "XgoPtr"}
			if obj.Clone != "" {
				field.Clone = "XgoClone"
			}
			l.Fields.Named[types.TypeString(types.Unalias(n.Type()), nil)] = field
		}
		if obj.Payload != "" {
			group.Unwrap = "Xgo" + obj.Payload
			// A re-exported wrapper's implementation also needs to accept
			// script payloads when called from a shared source file.
			if named, ok := types.Unalias(n.Type()).(*types.Named); ok && named.Obj().Pkg() != pkg {
				if plan := m.packagePlan(named.Obj().Pkg().Path()); plan.unwrap == "" {
					plan.unwrapPkg, plan.unwrap = pkg, group.Unwrap
				}
			}
		}
		group.Objects[name] = obj
	}
	if group.Unwrap != "" {
		for name, obj := range group.Objects {
			if obj.Value && obj.Unwrap == "" {
				obj.Unwrap = group.Unwrap
				group.Objects[name] = obj
			}
		}
	}
	return nil
}

func hasCallback(method *types.Func) bool {
	for arg := range method.Signature().Params().Variables() {
		if _, ok := arg.Type().Underlying().(*types.Signature); ok {
			return true
		}
	}
	return false
}

// Bind callbacks against the interface that declares them. A host can then
// attach an implementation of that interface without a concrete class.
func (c *classExport) prepareMethods(pkg *types.Package, g *packageBindings, root, work *objectBinding) error {
	iface := pkg.Scope().Lookup(c.work).Type().Underlying().(*types.Interface)
	project := types.NewPointer(pkg.Scope().Lookup(c.root).Type())
	shared := map[string]bool{}
	var supplied []string
	for embedded := range iface.EmbeddedTypes() {
		typ, ok := embedded.Underlying().(*types.Interface)
		if !ok {
			continue
		}
		name := types.TypeString(embedded, types.RelativeTo(pkg))
		if !token.IsExported(name) || !validPackageName(name) {
			continue
		}
		// An explicit binding can supply some of the work class callbacks
		// directly. Only infer the remaining methods on that receiver.
		if obj, exists := g.Objects[name]; exists {
			if obj.ScriptType == c.base {
				methods, _, err := selectMethods(obj, pkg, types.NewMethodSet(embedded), g.Auto)
				if err != nil {
					return fmt.Errorf("%s.%s: %w", pkg.Path(), name, err)
				}
				supplied = append(supplied, methods...)
			}
			continue
		}
		if !types.Implements(project, typ) {
			continue
		}
		var callbacks []string
		for m := range typ.Methods() {
			// Embedded method sets may overlap. Promote a method once,
			// through the first interface that supplies it.
			if m.Exported() && !shared[m.Name()] && hasCallback(m) {
				shared[m.Name()] = true
				callbacks = append(callbacks, m.Name())
			}
		}
		if len(callbacks) == 0 {
			continue
		}
		const base = "classCallbacks"
		root.Storage.Embed, work.Storage.Embed = base, base
		g.Objects[name] = objectBinding{ScriptType: base, Methods: callbacks}
		c.rootInherited = append(c.rootInherited, callbacks...)
	}
	var local []string
	var ordinary bool
	for m := range iface.Methods() {
		if !m.Exported() {
			continue
		}
		name := m.Name()
		if name == "Main" || hasCallback(m) {
			c.workInherited = append(c.workInherited, name)
			if name != "Main" && !shared[name] && !slices.Contains(supplied, name) {
				local = append(local, name)
			}
		} else {
			ordinary = true
		}
	}
	if _, exists := g.Objects[c.work]; !exists && len(local) > 0 {
		g.Objects[c.work] = objectBinding{ScriptType: c.base, Methods: local}
	}
	if g.CallbackInputs == nil {
		g.CallbackInputs = make(map[string]string)
	}
	if _, ok := g.CallbackInputs[c.work]; !ok {
		g.CallbackInputs[c.work] = "resolvePeer"
	}
	c.peer = g.CallbackInputs[c.work] == "resolvePeer"
	// A marker interface with only Main imposes no method restrictions
	// on the public work base.
	if ordinary {
		work.Interface = c.work
		work.HandleMethods = []string{"*"}
		work.Exclude = append(work.Exclude, c.workInherited...)
		c.workInherited = nil
	}
	return nil
}

func (c *classExport) importAlias(g *generator) string {
	return g.importAlias(types.NewPackage(c.importPath, path.Base(c.importPath)))
}

func viewBinding(field string) string { return "XgoView" + field }

func (c *classExport) bind(g *generator, pkg *types.Package) error {
	if c.prefix != "" {
		if err := g.emitScalarPointer(pkg); err != nil {
			return err
		}
	}
	target := c.importAlias(g)
	fw := g.importAlias(pkg)
	write := func(s string, args ...any) { fmt.Fprintf(&g.wrappers, s+"\n", args...) }
	write("func resolveProject(v any) *%s.%s {return &v.(*%s.%s).%s}", fw, c.root, target, c.root, c.root)
	write("func resolveWork(v any) *%s.%s {return &v.(*%s.%s).%s}", fw, c.base, target, c.wrapper, c.base)
	if c.peer {
		write("func resolvePeer(v %s.%s) any {return %s.Peer(v)}", fw, c.work, target)
	}
	for _, name := range slices.Sorted(maps.Keys(c.views)) {
		fields := c.views[name]
		typ := fw + "." + name
		read := "resolveProject(v)." + fields[0]
		if len(fields) > 1 {
			// Read the current service through its field address, even if
			// the framework replaced the service after attachment.
			read = "*v.(*" + typ + ")"
			for _, field := range fields {
				key, err := g.claimGenerated(pkg, viewBinding(field))
				if err != nil {
					return err
				}
				fmt.Fprintf(&g.calls, "%q:func(v any) any {if v==nil{return nil};return &resolveProject(v).%s},\n", key, field)
			}
		}
		write("func resolveView%s(v any) %s {return %s}", name, typ, read)
	}
	write("func XgoNew(names ...string) any {return %s.NewWithInstances(names...)}", target)
	write("func XgoMakeWork() any {return new(%s.%s)}", target, c.wrapper)
	write("func XgoLaunch(v any) { v.(*%s.%s).Main() }", target, c.root)
	// These signatures use only Go builtins. Reuse the normal direct host
	// emitter, including retained callbacks, when the bridge does not yet exist.
	for _, item := range []struct{ name, target, sig string }{
		{"XgoNew", "XgoNew", "func(...string) any"},
		{"XgoMakeWork", "XgoMakeWork", "func() any"},
		{"XgoLaunch", "XgoLaunch", "func(any)"},
		{"XgoLookup", target + ".Lookup", "func(any,string) any"},
		{"XgoGroup", target + ".BindGroup", "func(any,string,string,func(int),func(int,any))"},
		{"XgoRegister", target + ".Register", "func(any,any,func(),func(any),...any)"},
	} {
		if item.name == "XgoGroup" && c.prefix == "" {
			continue
		}
		key, err := g.claimGenerated(pkg, item.name)
		if err != nil {
			return err
		}
		t, err := types.Eval(token.NewFileSet(), nil, token.NoPos, item.sig)
		if err != nil {
			return err
		}
		sig := t.Type.(*types.Signature)
		if item.name == "XgoNew" && c.prefix != "" {
			// Route project construction through the per-instance class runtime
			// when installed. The fallback keeps generated source hosts working
			// when they intentionally omit class hooks.
			fmt.Fprintf(&g.calls, "%q:ixgo2.HostSpec{GoFunc:XgoNew,Invoke:func(f ixgo2.CallFrame){names:=ixgo2.HostSlice[string](f,0);if i:=f.Instance();i!=nil {if r:=i.ClassesRuntime();r!=nil {v,err:=r.NewRoot(names...);if err!=nil {panic(err)};f.SetAny(0,v);return}};f.SetAny(0,XgoNew(names...))}},\n", key)
			if g.contracts != nil {
				g.contracts[key] = bindingContract{script: signatureText(sig, slotNames(sig.Params()), resultList(slotNames(sig.Results())))}
			}
			continue
		}
		if err := g.emitFunction(sig, key, item.target, functionOptions{}); err != nil {
			return err
		}
	}
	return nil
}

// inferHandles only considers native functions used by the shared sources.
// Probe the whole signature before granting any part of it. For example, an
// ambiguous result must not leave an unused input handle behind.
func (c *classExport) inferHandles(pkg *types.Package, group *packageBindings, names []string) error {
	if len(names) == 0 {
		return nil
	}
	selected := groupEmitter{g: newGenerator(), pkg: pkg, group: *group}
	selected.group.Auto = true
	if err := selected.preparePackageFilters(); err != nil {
		return err
	}
	allowed, err := expand(group.Names, packageNames[*types.Func](pkg))
	if err != nil {
		return err
	}
	project := types.NewPointer(pkg.Scope().Lookup(c.root).Type())
	work := types.NewPointer(pkg.Scope().Lookup(c.base).Type())
next:
	for _, name := range names {
		if !selected.autoCandidate(name) || len(allowed) != 0 && !slices.Contains(allowed, name) {
			continue
		}
		fn := selected.inferenceFunc(name)
		if fn == nil || slices.Contains(group.NativeArgs, name) {
			continue
		}
		g := packageBindings{Path: pkg.Path(), Auto: true, Objects: make(map[string]objectBinding)}
		for v := range fn.Signature().Params().Variables() {
			handle, iface := localHandleInterface(pkg, v.Type())
			if iface == nil {
				continue
			}
			if selected.excluded[handle] || !types.Implements(project, iface) && !types.Implements(work, iface) {
				continue next
			}
			g.Handles = append(g.Handles, handle)
		}
		for v := range fn.Signature().Results().Variables() {
			handle, iface := localHandleInterface(pkg, v.Type())
			if iface == nil {
				continue
			}
			impl := uniqueHandleType(pkg, iface)
			if impl == "" || impl == c.root || impl == c.base || selected.excluded[handle] || selected.excluded[impl] {
				continue next
			}
			obj, exists := group.Objects[impl]
			if exists && obj.Interface != handle {
				continue next
			}
			obj.Interface = handle
			g.Objects[impl] = obj
			g.Handles = append(g.Handles, handle)
		}
		probe := groupEmitter{g: newGenerator(), pkg: pkg, group: g, used: make(map[string]bool)}
		if len(g.Handles) == 0 || probe.prepareReceivers() != nil {
			continue
		}
		filterMethods(&probe)
		if probe.emitMethods() != nil || probe.checkSymbol(fn) != nil {
			continue
		}
		for _, handle := range g.Handles {
			if !slices.Contains(group.Handles, handle) {
				group.Handles = append(group.Handles, handle)
			}
		}
		if group.Objects == nil {
			group.Objects = make(map[string]objectBinding)
		}
		maps.Copy(group.Objects, g.Objects)
	}
	return nil
}

func localHandleInterface(pkg *types.Package, t types.Type) (string, *types.Interface) {
	n, ok := t.(*types.Named)
	if !ok || n.Obj().Pkg() != pkg || !n.Obj().Exported() || n.TypeParams().Len() != 0 {
		return "", nil
	}
	iface, ok := n.Underlying().(*types.Interface)
	if !ok || iface.Empty() || !iface.IsMethodSet() {
		return "", nil
	}
	return n.Obj().Name(), iface
}

func uniqueHandleType(pkg *types.Package, iface *types.Interface) string {
	var match string
	for name, obj := range exportedObjects[*types.TypeName](pkg) {
		if obj.IsAlias() || nonGenericStruct(obj.Type()) == nil || !types.Implements(types.NewPointer(obj.Type()), iface) {
			continue
		}
		if match != "" {
			return ""
		}
		match = name
	}
	return match
}
