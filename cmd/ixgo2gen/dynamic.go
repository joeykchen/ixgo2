package main

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/joeykchen/ixgo2/internal/typecheck"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Class hooks are structural interfaces consumed by a native framework.
// A prefix by itself preserves the original, complete set of hooks.
type classHooks struct {
	Prefix                  string
	Name, Clone             bool
	ProjectField, WorkField bool
	GroupClass, SetGroup    bool
}

func (h classHooks) Fields() bool { return h.ProjectField || h.WorkField }
func (h classHooks) Groups() bool { return h.GroupClass || h.SetGroup }

// The mount contract distinguishes a generated method from a promoted one.
func (h classHooks) mountContract() string {
	return fmt.Sprintf("func(any,...any) %s name=%t fields=%t/%t clone=%t groups=%t/%t",
		h.Prefix, h.Name, h.ProjectField, h.WorkField, h.Clone, h.GroupClass, h.SetGroup)
}

// A nil selection lets a non-class host use the regular discovery path.
func parseClassHooks(option string) (*classHooks, error) {
	switch option {
	case "":
		return nil, nil
	case "-":
		return &classHooks{}, nil
	}
	prefix, list, partial := strings.Cut(option, ":")
	prefix = cmp.Or(prefix, "XGo")
	if !token.IsIdentifier(prefix) || !token.IsExported(prefix) {
		return nil, fmt.Errorf("-classhooks requires an exported prefix, got %q", prefix)
	}
	enabled := map[string]bool{"name": !partial, "clone": !partial, "fields": !partial, "groups": !partial}
	if partial {
		for key := range strings.SplitSeq(list, ",") {
			on, valid := enabled[key]
			if !valid {
				return nil, fmt.Errorf("-classhooks: expected name, fields, clone or groups, got %q", key)
			}
			if on {
				return nil, fmt.Errorf("-classhooks: duplicate %q", key)
			}
			enabled[key] = true
		}
	}
	return &classHooks{
		Prefix: prefix, Name: enabled["name"], Clone: enabled["clone"],
		ProjectField: enabled["fields"], WorkField: enabled["fields"],
		GroupClass: enabled["groups"], SetGroup: enabled["groups"],
	}, nil
}

// Only a missing or incompatible launcher permits automatic discovery
// to continue as a plain host.
type launcherMismatch string

func (e launcherMismatch) Error() string { return "dynamic: " + string(e) }

// XGo's variadic project entry supplies the public work interface. The
// class directive in gox.mod supplies its concrete embedded base instead.
// An empty name denotes the anonymous interface{ Main() } protocol.
func newClassExport(pkg *types.Package, root, base string, hooks *classHooks) (*classExport, error) {
	name := "XGot_" + root + "_Main"
	entry := pkg.Path() + "." + name
	fn, ok := pkg.Scope().Lookup(name).(*types.Func)
	if !ok {
		return nil, launcherMismatch("missing " + entry)
	}
	sig := fn.Signature()
	if !sig.Variadic() || sig.Params().Len() != 2 || sig.Results().Len() != 0 || sig.TypeParams().Len() != 0 {
		return nil, launcherMismatch("expected " + entry + " to take a project and variadic work classes")
	}
	// The launcher must accept the generated project with its embedded
	// framework base. A concrete project parameter cannot accept the wrapper.
	project := entryInterface(sig.Params().At(0).Type(), "Main", "MainEntry")
	if project == nil {
		return nil, launcherMismatch(entry + " needs a project interface compatible with Main() and MainEntry()")
	}
	work := types.Unalias(sig.Params().At(1).Type()).(*types.Slice).Elem()
	c := &classExport{path: pkg.Path(), entryFunc: fn.Name(), root: root, base: base, project: project}
	iface := entryInterface(work, "Main")
	if _, anon := work.(*types.Interface); anon && iface != nil && iface.NumMethods() == 1 && iface.Method(0).Name() == "Main" {
		c.wrapper = anonymousWrapper(root, base)
	} else {
		typ := types.TypeString(work, types.RelativeTo(pkg))
		if iface == nil || !validPackageName(typ) || !token.IsExported(typ) {
			return nil, launcherMismatch(entry + " needs a local exported work interface compatible with Main() or interface{Main()}")
		}
		c.work, c.wrapper = typ, typ
	}
	if hooks != nil {
		c.hooks = *hooks
	} else if err := c.inferHooks(pkg, iface, work); err != nil {
		return nil, err
	}
	return c, nil
}

// Method inference and public helpers must agree on which members are
// already provided by an embedded framework base.
func nativeMember(pkg *types.Package, base, name string) types.Object {
	if t := pkg.Scope().Lookup(base); t != nil {
		member, _, _ := types.LookupFieldOrMethod(t.Type(), true, nil, name)
		return member
	}
	return nil
}

// Infer only structural requirements the embedded framework does not
// already satisfy. Frameworks using optional type assertions have no such
// requirements and use the complete XGo protocol.
func (c *classExport) inferHooks(pkg *types.Package, work *types.Interface, item types.Type) error {
	h := &c.hooks
	str := types.Typ[types.String]
	rules := [...]struct {
		iface             *types.Interface
		base, suffix      string
		enable, companion *bool
		params, results   []types.Type
	}{
		{work, c.base, "ClassName", &h.Name, nil, nil, []types.Type{str}},
		{work, c.base, "CloneMain", &h.Clone, nil, []types.Type{item}, nil},
		{work, c.base, "FieldPtr", &h.WorkField, &h.ProjectField, []types.Type{str}, []types.Type{anyType}},
		{c.project, c.root, "FieldPtr", &h.ProjectField, &h.WorkField, []types.Type{str}, []types.Type{anyType}},
		{c.project, c.root, "GroupClass", &h.GroupClass, &h.SetGroup, []types.Type{str}, []types.Type{str}},
		{c.project, c.root, "SetGroup", &h.SetGroup, &h.GroupClass, []types.Type{str, types.NewSlice(item)}, nil},
	}
	for _, rule := range rules {
		for m := range rule.iface.Methods() {
			prefix, ok := strings.CutSuffix(m.Name(), rule.suffix)
			if !ok || !token.IsExported(prefix) {
				continue
			}
			sig := m.Signature()
			if sig.Variadic() || !tupleMatches(sig.Params(), rule.params...) || !tupleMatches(sig.Results(), rule.results...) {
				continue
			}
			if fn, ok := nativeMember(pkg, rule.base, m.Name()).(*types.Func); ok && types.Identical(fn.Type(), sig) {
				continue
			}
			if h.Prefix != "" && h.Prefix != prefix {
				return fmt.Errorf("dynamic: %s.%s: conflicting class hook prefixes %q and %q, use one prefix for generated hooks",
					pkg.Path(), c.entryFunc, h.Prefix, prefix)
			}
			h.Prefix, *rule.enable = prefix, true
		}
	}
	// With no required hooks, offer the default protocol. Otherwise fill
	// just the companions of required methods. Keep native members intact.
	optional := h.Prefix == ""
	h.Prefix = cmp.Or(h.Prefix, "XGo")
	for _, rule := range rules {
		needed := optional || rule.companion != nil && *rule.companion
		if needed && !*rule.enable {
			*rule.enable = nativeMember(pkg, rule.base, h.Prefix+rule.suffix) == nil
		}
	}
	return nil
}

// Generated entry methods shadow the embedded base. Interfaces may omit
// them, but any declared entry must agree with the generated signature.
func entryInterface(t types.Type, entries ...string) *types.Interface {
	iface, _ := t.Underlying().(*types.Interface)
	if iface == nil {
		return nil
	}
	for m := range iface.Methods() {
		if slices.Contains(entries, m.Name()) {
			sig := m.Signature()
			if sig.Params().Len() != 0 || sig.Results().Len() != 0 {
				return nil
			}
		}
	}
	return iface
}

func anonymousWrapper(root, base string) string {
	for _, candidate := range []string{"Work", "WorkItem"} {
		if candidate != root && candidate != base {
			return candidate
		}
	}
	return "WorkClass"
}

// The generated constructors share a package with both native types.
func (c *classExport) helperName(name string) string {
	for name == c.root || name == c.wrapper {
		name += "_"
	}
	return name
}

// generateDynamic emits only the concrete layouts and typed framework
// hooks. Both native classes embed their framework base first, and a work
// class carries its owner second, as in a natively compiled XGo project.
func (c *classExport) generateDynamic(pkg *types.Package, target string) ([]byte, error) {
	root, work, name := c.root, c.base, c.wrapper
	if !validPackageName(target) || target == "main" {
		return nil, fmt.Errorf("dynamic: invalid target %q", target)
	}
	// The generated binding table keys each native resolver by base name.
	if root == work {
		return nil, fmt.Errorf("dynamic: project and work classes need distinct bases, both use %s.%s", pkg.Path(), root)
	}
	for _, class := range []string{root, work} {
		typ, ok := pkg.Scope().Lookup(class).(*types.TypeName)
		if !ok || !typ.Exported() {
			return nil, fmt.Errorf("dynamic: missing exported base %s.%s", pkg.Path(), class)
		}
		if _, ok := typ.Type().Underlying().(*types.Struct); !ok {
			return nil, fmt.Errorf("dynamic: expected %s.%s to be a struct", pkg.Path(), class)
		}
		if hasTypeParams(typ.Type()) {
			return nil, fmt.Errorf("dynamic: expected a concrete base for %s.%s", pkg.Path(), class)
		}
	}
	native := "framework." + c.work
	if c.work == "" {
		native = "interface{Main()}"
	}
	// Keep the embedded type and its promoted API available to the launcher.
	method := func(base, name string) string {
		for name == base || nativeMember(pkg, base, name) != nil {
			name += "_"
		}
		return name
	}
	var source bytes.Buffer
	err := dynamicSource.Execute(&source, struct {
		Package, Path, Root, Work, Base, Native, Entry string
		Model, New, Original, NewWork, Group, Owner    string
		Hooks                                          classHooks
	}{
		Package: target, Path: strconv.Quote(pkg.Path()), Root: root, Work: name,
		Base: work, Native: native, Entry: c.entryFunc, Hooks: c.hooks,
		Model: c.helperName("Model"), New: c.helperName("New"),
		Original: method(root, "Original"), NewWork: method(root, "NewWork"),
		Group: method(root, "Group"), Owner: method(work, "Owner"),
	})
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "classes_gen.go", source.Bytes(), parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	if err := c.checkEntry(pkg, fset, f); err != nil {
		return nil, fmt.Errorf("dynamic: %s.%s: %w", pkg.Path(), c.entryFunc, err)
	}
	source.Reset()
	if err := format.Node(&source, fset, f); err != nil {
		return nil, err
	}
	return source.Bytes(), nil
}

// Check the actual wrapper declarations before publishing any artifacts.
// The framework may require promoted methods, including private ones. A
// generated field or method can also shadow an otherwise valid promotion.
func (c *classExport) checkEntry(pkg *types.Package, fset *token.FileSet, f *ast.File) error {
	// Storage is opaque to the entry signature. Allow cold generation in
	// a framework module that does not yet depend on the runtime.
	const path = xgoPath + "/dynamic"
	storage, _, err := typecheck.Declarations(fset, path, `package dynamic
type Instance interface{}
type ClassModel struct{}
type Groups[W any] struct{}`)
	if err != nil {
		return err
	}
	cfg := types.Config{IgnoreFuncBodies: true, Importer: xgofront.Packages{pkg.Path(): pkg, path: storage}}
	wrappers, err := cfg.Check(cmp.Or(c.importPath, f.Name.Name), fset, []*ast.File{f}, nil)
	if err != nil {
		return err
	}
	call := fmt.Sprintf("framework.%s((*%s)(nil), (*%s)(nil))", c.entryFunc, c.root, c.wrapper)
	if _, err := types.Eval(fset, wrappers, f.Package, call); err != nil {
		return err
	}
	// A launcher can require native hooks directly. The script has the
	// entry methods and the embedded base, but no wrapper of its own.
	hooks := func(class string, required *types.Interface) []string {
		var names []string
		wrapper := wrappers.Scope().Lookup(class).Type().(*types.Named)
		for method := range wrapper.Methods() {
			name := method.Name()
			if name != "Main" && name != "MainEntry" {
				if fn, _, _ := types.LookupFieldOrMethod(required, false, nil, name); fn != nil {
					names = append(names, name)
				}
			}
		}
		return names
	}
	c.projectHooks = hooks(c.root, c.project)
	if c.work != "" {
		c.workHooks = hooks(c.wrapper, pkg.Scope().Lookup(c.work).Type().Underlying().(*types.Interface))
	}
	return nil
}

var dynamicSource = template.Must(template.New("dynamic").Parse(`// Code generated by ixgo2gen. DO NOT EDIT.

// Package {{.Package}} connects the native framework to dynamic XGo classes.
package {{.Package}}

import (
    "` + xgoPath + `/dynamic"
    framework {{.Path}}
)

// {{.Root}} owns the original work classes in declaration order.
type {{.Root}} struct {
    framework.{{.Root}}
    originals map[string]*{{.Work}}
    data dynamic.Instance
    order []{{.Native}}
{{if .Hooks.Groups}}    groups dynamic.Groups[{{.Work}}]
{{end -}}
}

// {{.Work}} is a native work class with per-instance script storage.
type {{.Work}} struct {
    framework.{{.Base}}
    owner *{{.Root}}
    class string
    data dynamic.Instance
}

// {{.New}} creates the original work classes in declaration order.
func {{.New}}(names ...string) *{{.Root}} {
    p:=&{{.Root}}{originals:make(map[string]*{{.Work}},len(names)), order:make([]{{.Native}},len(names))}
    for i,name:=range names {
        if name=="" || p.originals[name]!=nil {panic("empty or duplicate class: "+name)}
        w:=p.{{.NewWork}}(name)
        p.originals[name],p.order[i]=w,w
    }
    return p
}

// {{.Original}} returns the original work class, or nil for an unknown name.
func (p *{{.Root}}) {{.Original}}(name string) *{{.Work}} {return p.originals[name]}

// {{.NewWork}} creates a native work object for cloning or group membership.
// It has no script state until attached by the corresponding hook.
func (p *{{.Root}}) {{.NewWork}}(class string) *{{.Work}} {return &{{.Work}}{owner:p,class:class}}

// {{.Owner}} returns the project that created this work object.
func (w *{{.Work}}) {{.Owner}}() *{{.Root}} {return w.owner}

// Main enters the native framework.
func (p *{{.Root}}) Main(){framework.{{.Entry}}(p,p.order...)}
func (p *{{.Root}}) MainEntry(){dynamic.Run(p.data)}
func (w *{{.Work}}) Main(){dynamic.Run(w.data)}
{{if or .Hooks.Clone .Hooks.SetGroup}}
func (p *{{.Root}}) accepts(w *{{.Work}}, class string) bool {
    if p==nil || w==nil || w.owner!=p || w.class!=class {return false}
    original:=p.originals[class]
    return original!=nil && original!=w
}
{{end}}
{{if .Hooks.Name}}func (w *{{.Work}}) {{.Hooks.Prefix}}ClassName() string {return w.class}
{{end}}{{if .Hooks.Clone}}func (w *{{.Work}}) {{.Hooks.Prefix}}CloneMain(source {{.Native}}) {
    src,_:=source.(*{{.Work}})
    if src==nil || src==w || !src.owner.accepts(w,src.class){{if .Hooks.Groups}} || src.owner.groups.Contains(w){{end}} {
        panic("dynamic: invalid clone parent or target")
    }
    w.data=nil
    if parent:=src.data; parent!=nil && parent.Fork(w) { w.Main() }
}

{{end}}{{if .Hooks.ProjectField}}func (p *{{.Root}}) {{.Hooks.Prefix}}FieldPtr(name string)any{
    if w:=p.originals[name];w!=nil{return w}
    return dynamic.FieldPtr(p.data,name)
}
{{end}}{{if .Hooks.WorkField}}func (w *{{.Work}}) {{.Hooks.Prefix}}FieldPtr(name string)any{return dynamic.FieldPtr(w.data,name)}

{{end}}{{if .Hooks.Groups}}func (p *{{.Root}}) {{.Group}}(name string)[]*{{.Work}} {return p.groups.Items(name)}
{{end}}{{if .Hooks.GroupClass}}func (p *{{.Root}}) {{.Hooks.Prefix}}GroupClass(name string)string{return p.groups.Class(name)}
{{end}}{{if .Hooks.SetGroup}}func (p *{{.Root}}) {{.Hooks.Prefix}}SetGroup(name string,values []{{.Native}}){
    dynamic.Replace(&p.groups,name,values,p.accepts,func(w *{{.Work}}){w.data=nil})
}

{{end}}// {{.Model}} connects the native project and its work classes to the script.
func {{.Model}}() dynamic.ClassModel {
    return dynamic.ClassModel{
        New: func(names ...string)any{return {{.New}}(names...)},
        Lookup: func(owner any,name string)any{return owner.(*{{.Root}}).{{.Original}}(name)},
        Register: func(owner any, inst dynamic.Instance) {
            switch obj:=owner.(type) {
            case *{{.Root}}: obj.data=inst
            case *{{.Work}}: obj.data=inst
            default: panic("dynamic: invalid native class")
            }
        },
        {{if .Hooks.Groups}}Group:func(owner any,field,class string,publish func(int,func(int)any)){
            p:=owner.(*{{.Root}})
            p.groups.Declare(p.originals,field,class,dynamic.Publisher[{{.Work}}](publish))
        },{{end}}
    }
}

// IXGoScriptObject returns the attached script project for callback arguments.
func (p *{{.Root}}) IXGoScriptObject() any {
	if p==nil{return nil}
	return dynamic.Self(p.data)
}

// IXGoScriptObject returns the attached script object for callback arguments.
func (w *{{.Work}}) IXGoScriptObject() any {
	if w==nil{return nil}
	return dynamic.Self(w.data)
}
`))
