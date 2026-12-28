package main

import (
	"bytes"
	"cmp"
	"fmt"
	"go/format"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"text/template"
)

// Discovery and the first-run model must use the same method names.
func classHookPrefix(hooks string) string {
	if hooks == "-" {
		return ""
	}
	return cmp.Or(hooks, "XGo")
}

// XGo's variadic project entry supplies the public work interface. The
// class directive in gox.mod supplies its concrete embedded base instead.
// An empty name denotes the anonymous interface{ Main() } protocol.
func newClassExport(pkg *types.Package, root, base, hooks string) (*classExport, error) {
	name := "XGot_" + root + "_Main"
	fn, ok := pkg.Scope().Lookup(name).(*types.Func)
	if !ok {
		return nil, fmt.Errorf("dynamic: missing %s.%s", pkg.Path(), name)
	}
	sig := fn.Signature()
	if !sig.Variadic() || sig.Params().Len() != 2 || sig.Results().Len() != 0 || sig.TypeParams().Len() != 0 {
		return nil, fmt.Errorf("dynamic: expected %s.%s to take a project and variadic work classes", pkg.Path(), name)
	}
	// The launcher must accept the generated project with its embedded
	// framework base. A concrete project parameter cannot accept the wrapper.
	project := entryInterface(sig.Params().At(0).Type(), "Main", "MainEntry")
	if project == nil {
		return nil, fmt.Errorf("dynamic: %s.%s needs a project interface compatible with Main() and MainEntry()", pkg.Path(), name)
	}
	work := types.Unalias(sig.Params().At(1).Type()).(*types.Slice).Elem()
	c := &classExport{
		path: pkg.Path(), root: root, base: base, project: project,
		prefix: classHookPrefix(hooks),
	}
	iface := entryInterface(work, "Main")
	if _, anon := work.(*types.Interface); anon && iface != nil && iface.NumMethods() == 1 && iface.Method(0).Name() == "Main" {
		c.wrapper = anonymousWrapper(root, base)
		return c, nil
	}
	typ := types.TypeString(work, types.RelativeTo(pkg))
	if iface == nil || !validPackageName(typ) || !token.IsExported(typ) {
		return nil, fmt.Errorf("dynamic: %s.%s needs a local exported work interface compatible with Main() or interface{Main()}", pkg.Path(), name)
	}
	c.work, c.wrapper = typ, typ
	return c, nil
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

// generateDynamic emits only the concrete layouts and typed framework
// hooks. Both native classes embed their framework base first, and a work
// class carries its owner second, as in a natively compiled XGo project.
func (c *classExport) generateDynamic(pkg *types.Package, target string) ([]byte, error) {
	root, work, prefix, name := c.root, c.base, c.prefix, c.wrapper
	if !validPackageName(target) || target == "main" {
		return nil, fmt.Errorf("dynamic: invalid target %q", target)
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
	// Embedded bases and the owner field have the same names as their
	// types. Detect collisions before replacing a working host package.
	declarations := []string{"New", "Instance", "Register", "Lookup", "Peer"}
	projectMembers := []string{name + "s", "Data", "Main", "MainEntry", "IXGoScriptObject"}
	workMembers := []string{"Class", "Data", "Main", "IXGoScriptObject"}
	if prefix != "" {
		declarations = append(declarations, "BindGroup")
		projectMembers = append(projectMembers, "Group", "DeclareGroup", prefix+"FieldPtr", prefix+"GroupClass", prefix+"SetGroup")
		workMembers = append(workMembers, prefix+"ClassName", prefix+"CloneMain", prefix+"FieldPtr")
	}
	if root == work || slices.Contains(projectMembers, root) {
		return nil, fmt.Errorf("dynamic: project name %s conflicts with a generated class member", root)
	}
	for _, base := range []string{root, work} {
		if slices.Contains(workMembers, base) {
			return nil, fmt.Errorf("dynamic: base name %s conflicts with a generated class member", base)
		}
	}
	for _, class := range []string{root, name} {
		if slices.Contains(declarations, class) {
			return nil, fmt.Errorf("dynamic: class %s conflicts with a generated declaration", class)
		}
	}
	return renderClass(dynamicSource, struct{ Package, Path, Root, Work, Base, Hook, Native string }{
		target, strconv.Quote(pkg.Path()), root, name, work, prefix, native,
	})
}

func renderClass(t *template.Template, args any) ([]byte, error) {
	var source bytes.Buffer
	if err := t.Execute(&source, args); err != nil {
		return nil, err
	}
	return format.Source(source.Bytes())
}

var dynamicSource = template.Must(template.New("dynamic").Parse(`// Code generated by ixgo2gen. DO NOT EDIT.

// Package {{.Package}} connects the native framework to dynamic XGo classes.
package {{.Package}}

import (
    "` + xgoPath + `/dynamic"
    framework {{.Path}}
)

// Instance is the script side of a project or work class.
type Instance = dynamic.Instance

// {{.Root}} owns the original work classes in declaration order.
type {{.Root}} struct {
    framework.{{.Root}}
    {{.Work}}s map[string]*{{.Work}}
    Data Instance
    order []{{.Native}}
{{if .Hook}}    groups dynamic.Groups[{{.Work}}]
{{end -}}
}

// {{.Work}} is a native work class with per-instance script storage.
type {{.Work}} struct {
    framework.{{.Base}}
    {{.Root}} *{{.Root}}
    Class string
    Data Instance
}

// New creates the original work classes in declaration order.
func New(names ...string) *{{.Root}} {
    p:=&{{.Root}}{ {{.Work}}s:make(map[string]*{{.Work}},len(names)), order:make([]{{.Native}},len(names))}
    for i,name:=range names {
        if name=="" || p.{{.Work}}s[name]!=nil {panic("empty or duplicate class: "+name)}
        w:=&{{.Work}}{ {{.Root}}:p,Class:name}
        p.{{.Work}}s[name],p.order[i]=w,w
    }
    return p
}

// Main enters the native framework.
func (p *{{.Root}}) Main(){framework.XGot_{{.Root}}_Main(p,p.order...)}
func (p *{{.Root}}) MainEntry(){dynamic.Run(p.Data)}
func (w *{{.Work}}) Main(){dynamic.Run(w.Data)}
{{if .Hook}}func (w *{{.Work}}) {{.Hook}}ClassName() string {return w.Class}
func (w *{{.Work}}) {{.Hook}}CloneMain(source {{.Native}}) {
    w.Data=nil
    if parent:=source.(*{{.Work}}).Data; parent!=nil && parent.Fork(w) { w.Main() }
}

func (p *{{.Root}}) {{.Hook}}FieldPtr(name string)any{
    if w:=p.{{.Work}}s[name];w!=nil{return w}
    return dynamic.FieldPtr(p.Data,name)
}
func (w *{{.Work}}) {{.Hook}}FieldPtr(name string)any{return dynamic.FieldPtr(w.Data,name)}

func (p *{{.Root}}) DeclareGroup(name,class string,publish func([]*{{.Work}})){
    p.groups.Declare(p.{{.Work}}s,name,class,publish)
}
func (p *{{.Root}}) Group(name string)[]*{{.Work}} {return p.groups.Items(name)}
func (p *{{.Root}}) {{.Hook}}GroupClass(name string)string{return p.groups.Class(name)}
func (p *{{.Root}}) {{.Hook}}SetGroup(name string,values []{{.Native}}){
    dynamic.Replace(&p.groups,name,values,func(w *{{.Work}},class string) bool {
        return w.{{.Root}}==p && w.Class==class && w!=p.{{.Work}}s[class]
    },func(w *{{.Work}}){w.Data=nil})
}

{{end}}// Register attaches the VM instance directly to the native object.
func Register(owner any, inst Instance) {
    switch obj:=owner.(type) {
    case *{{.Root}}: obj.Data=inst
    case *{{.Work}}: obj.Data=inst
    default: panic("dynamic: invalid native class")
    }
}

// IXGoScriptObject returns the attached script project for callback arguments.
func (p *{{.Root}}) IXGoScriptObject() any {
	if p==nil{return nil}
	return dynamic.Self(p.Data)
}

// IXGoScriptObject returns the attached script object for callback arguments.
func (w *{{.Work}}) IXGoScriptObject() any {
	if w==nil{return nil}
	return dynamic.Self(w.Data)
}

// Peer returns the exact script instance{{if .Hook}}, including for same-name clones{{end}}.
func Peer(v any)any {
    w,_:=v.(*{{.Work}})
    return w.IXGoScriptObject()
}

func Lookup(owner any,name string)any{return owner.(*{{.Root}}).{{.Work}}s[name]}
{{if .Hook}}func BindGroup(owner any,field,class string,publish func(int,func(int)any)){
    owner.(*{{.Root}}).DeclareGroup(field,class,dynamic.Publisher[{{.Work}}](publish))
}
{{end}}`))
