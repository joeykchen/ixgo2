package main

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"text/template"
)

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
	// The generated lifecycle belongs to the class, independently of the
	// interfaces a framework chooses to consume or where it declares them.
	switch hooks {
	case "":
		hooks = "XGo"
	case "-":
		hooks = ""
	}
	c := &classExport{
		path: pkg.Path(), root: root, base: base, project: project,
		prefix: hooks,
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
	if !validPackageName(target) || target == "main" || !validPackageName(prefix+"FieldPtr") || !token.IsExported(prefix+"FieldPtr") {
		return nil, fmt.Errorf("dynamic: invalid target %q or hook prefix %q", target, prefix)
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
	projectMembers := []string{name + "s", "Data", "Main", "Entry", "Bind", "MainEntry", "IXGoScriptObject"}
	workMembers := []string{"Class", "Data", "Main", "IXGoScriptObject"}
	if prefix != "" {
		projectMembers = append(projectMembers, "Lookup", "Group", "DeclareGroup", prefix+"FieldPtr", prefix+"GroupClass", prefix+"SetGroup")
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
		switch class {
		case "New", "Instance", "NewInstance", "NewWithInstances", "Register", "Lookup", "BindGroup", "Peer":
			return nil, fmt.Errorf("dynamic: class %s conflicts with a generated declaration", class)
		}
	}
	var source bytes.Buffer
	args := struct{ Package, Path, Root, Work, Base, Hook, Native string }{target, strconv.Quote(pkg.Path()), root, name, work, prefix, native}
	if err := dynamicSource.Execute(&source, args); err != nil {
		return nil, err
	}
	return format.Source(source.Bytes())
}

var dynamicSource = template.Must(template.New("dynamic").Parse(`// Code generated by ixgo2gen. DO NOT EDIT.

// Package {{.Package}} connects the native framework to dynamic XGo classes.
package {{.Package}}

import (
    "` + xgoPath + `/dynamic"
	{{if .Hook}}
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
	{{end}}
    framework {{.Path}}
)

// {{.Root}} holds one project. Hosts may replace {{if .Hook}}Entry, Bind and Lookup{{else}}Entry and Bind{{end}} before Main.
type {{.Root}} struct {
    framework.{{.Root}}
    {{.Work}}s map[string]*{{.Work}}
    Data any
    Entry func(*{{.Root}})
    Bind func(target,source *{{.Work}})
{{if .Hook}}    Lookup func(target *{{.Work}},name string)(any,bool)
{{end}}    order []{{.Native}}
{{if .Hook}}    groups dynamic.Groups[{{.Work}}]
{{end -}}
}

// {{.Work}} is a native work class with per-instance script storage.
type {{.Work}} struct {
    framework.{{.Base}}
    {{.Root}} *{{.Root}}
    Class string
    Data any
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
func (p *{{.Root}}) MainEntry(){if p.Entry!=nil {p.Entry(p)}}
func (w *{{.Work}}) Main(){if f:=w.{{.Root}}.Bind; f!=nil {f(w,nil)}}
{{if .Hook}}func (w *{{.Work}}) {{.Hook}}ClassName() string {return w.Class}
func (w *{{.Work}}) {{.Hook}}CloneMain(source {{.Native}}) {
    w.Data=nil
    if f:=w.{{.Root}}.Bind; f!=nil {f(w,source.(*{{.Work}}))}
}

func (p *{{.Root}}) {{.Hook}}FieldPtr(name string)any{
    if w:=p.{{.Work}}s[name];w!=nil{return w}
    return dynamic.FieldPtr(p.Lookup,nil,name)
}
func (w *{{.Work}}) {{.Hook}}FieldPtr(name string)any{return dynamic.FieldPtr(w.{{.Root}}.Lookup,w,name)}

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

{{end}}type Instance = dynamic.Instance

{{if .Hook}}func NewInstance(self any, main func(), clone func(any), fields ...any) *Instance {
    return dynamic.NewInstance(self,main,clone,fields...)
}

{{end}}// NewWithInstances installs default callbacks for interpreter-managed data.
func NewWithInstances(names ...string)*{{.Root}} {
    p:=New(names...)
    p.Entry=func(root *{{.Root}}){dynamic.Run(root.Data)}
{{if .Hook}}    p.Bind=func(w,source *{{.Work}}){dynamic.Bind(w,source,func(item *{{.Work}})any{return item.Data})}
    p.Lookup=func(w *{{.Work}},name string)(any,bool){
        if w!=nil{return dynamic.Lookup(w.Data,name)}
        return dynamic.Lookup(p.Data,name)
    }
{{else}}    p.Bind=func(w,_ *{{.Work}}){dynamic.Run(w.Data)}
{{end}}    return p
}

{{if .Hook}}// Register attaches callbacks and live fields to a project or work class.
func Register(owner,self any,main func(),clone func(any),fields ...any){
    inst:=NewInstance(self,main,clone,fields...)
{{else}}// Register attaches a script instance and its entry callback.
func Register(owner,self any,main func(),_ func(any),_ ...any){
    inst:=dynamic.NewInstance(self,main,nil)
{{end}}    switch obj:=owner.(type) {
    case *{{.Root}}: obj.Data=inst
    case *{{.Work}}: obj.Data=inst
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
{{if .Hook}}func BindGroup(owner any,field,class string,reset func(int),bind func(int,any)){
    owner.(*{{.Root}}).DeclareGroup(field,class,dynamic.Publisher[{{.Work}}](reset,bind))
}

// classModel adapts the generated lifecycle to ixgo2's generic class runtime.
// The root is indirect so a factory can allocate it on the first NewRoot call.
func classModel(root **{{.Root}}) ixgo2.ClassModel {
    return ixgo2.ClassModel{
        New: func(class ixgo2.Class) any {
            if class.Name == "{{.Root}}" {
                return *root
            }
            return &{{.Work}}{ {{.Root}}: *root, Class: class.Name }
        },
        NewRoot: func(_ ixgo2.Class, names []string) any {
            *root = NewWithInstances(names...)
            return *root
        },
        Attach: func(_ ixgo2.Class, script, native any, _ bool) {
            switch object := native.(type) {
            case *{{.Root}}:
                object.Data = script
            case *{{.Work}}:
                object.Data = script
            }
        },
        Clone: func(_ ixgo2.Class, target, source any) {
            targetWork, targetOK := target.(*{{.Work}})
            sourceWork, sourceOK := source.({{.Native}})
            if targetOK && sourceOK {
                targetWork.{{.Hook}}CloneMain(sourceWork)
            }
        },
        Group: func(group ixgo2.ClassGroup, values []any) {
            items := make([]{{.Native}}, len(values))
            for i, value := range values {
                items[i] = value.({{.Native}})
            }
            (*root).{{.Hook}}SetGroup(group.Field, items)
        },
        Field: func(owner any, name string) any {
            switch object := owner.(type) {
            case *{{.Root}}:
                return object.{{.Hook}}FieldPtr(name)
            case *{{.Work}}:
                return object.{{.Hook}}FieldPtr(name)
            default:
                return nil
            }
        },
    }
}

// ClassModel adapts an existing native root to ixgo2's generic class runtime.
func ClassModel(root *{{.Root}}) ixgo2.ClassModel { return classModel(&root) }

// ClassModelFactory returns an isolated lifecycle model for one VM instance.
// The root and all callbacks are created lazily by the first NewRoot call.
func ClassModelFactory() func() ixgo2.ClassModel {
    return func() ixgo2.ClassModel {
        var root *{{.Root}}
        return classModel(&root)
    }
}
{{end}}`))
