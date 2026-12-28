package xgo

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

func validName(name string) bool { return name != "_" && token.IsIdentifier(name) }

// ClassMount supplies trusted Go source for the host-specific parts of class
// initialization. Lookup returns a handle expression for a singleton. Attach
// returns a statement connecting a script object and a handle. Group registers
// the generated reset func(int) and put func(int, any) expressions. Omit
// Lookup or Group to skip that kind of binding.
type ClassMount struct {
	Lookup func(class string) string
	Attach func(instance, handle string) string
	Group  func(group ClassGroup, reset, put string) string
}

// MountSource returns Go statements for the body of the project's setup
// method. It reuses XGo's initialized singletons. Reset publishes a fresh
// slice, and each put constructs a new instance linked to the same project.
func (c *Classes) MountSource(receiver string, m ClassMount) (string, error) {
	return c.mountSource(receiver, m, false)
}

func (c *Classes) mountSource(receiver string, m ClassMount, workArgs bool) (string, error) {
	if !validName(receiver) || m.Attach == nil {
		return "", fmt.Errorf("xgo: class mount requires a receiver identifier and Attach")
	}
	var code strings.Builder
	if m.Lookup != nil {
		for i, instance := range c.Instances {
			fmt.Fprintln(&code, mountInstance(receiver, instance, i, workArgs, m))
		}
	}
	if m.Group != nil {
		for _, group := range c.Groups {
			// Prefix locals so a receiver named i, n or item is never shadowed.
			field := receiver + "." + group.Field
			reset := fmt.Sprintf("func(%[1]sN int){ %[2]s=make([]*%[3]s,%[1]sN) }", receiver, field, group.Class)
			put := fmt.Sprintf(`func(%[1]sI int, %[1]sHandle any){
				%[1]sItem := &%[2]s{%[3]s:%[1]s}
				%[4]s
				%[5]s[%[1]sI] = %[1]sItem
			}`, receiver, group.Class, c.Root.Name, m.Attach(receiver+"Item", receiver+"Handle"), field)
			fmt.Fprintln(&code, m.Group(group, reset, put))
		}
	}
	return code.String(), nil
}

func mountInstance(receiver string, instance Class, index int, workArgs bool, m ClassMount) string {
	item := receiver + "." + instance.Name
	if workArgs {
		item = fmt.Sprintf("xgoWork[%d].(*%s)", index, instance.Name)
	}
	return m.Attach(item, m.Lookup(instance.Name))
}

// ClassLifecycle describes a project whose instances are owned by a host.
// New, Lookup, Group and Register are trusted Go expressions naming functions.
// Setup names the method the framework calls after XGo constructs the project.
type ClassLifecycle struct {
	// VM links the standard XGo entry, attachment and field methods into
	// the class plan. Custom source lifecycles use New and Register instead.
	VM     bool   `json:"-"`
	Setup  string `json:"setup,omitempty"`
	New    string `json:"new"`              // func(names ...string) any
	Lookup string `json:"lookup,omitempty"` // func(project any, name string) any
	Group  string `json:"group,omitempty"`  // func(project any, field, class string, reset func(int), put func(int, any))

	// Register selects the standard lifecycle, in place of Project and Bind.
	// It names a function taking (handle, self any, main func(), fork func(any),
	// fields ...any). A project or a class without cloning passes a nil fork.
	// Attach is called on the embedded base with the handle. Work classes
	// also receive a cloned flag if CloneFlag is set. The method names default to
	// XgoSetup, XgoAttach and MainEntry. Work classes use Main, or
	// pass a nil entry callback when they only declare other methods.
	Register    string       `json:"register,omitempty"`
	Attach      string       `json:"attach,omitempty"`
	ProjectMain string       `json:"project_main,omitempty"`
	Fields      *ClassFields `json:"fields,omitempty"`

	// Factory optionally names a generated func() any that constructs the
	// project, calls its Main and returns the base's Native() (default XgoNative).
	Factory string `json:"factory,omitempty"`
	Native  string `json:"native,omitempty"`
	// Launch names a func(any) called with Factory's result only by the
	// generated package main. Explicit factories and custom mains stay independent.
	Launch string `json:"launch,omitempty"`
	// WorkArgs mounts the instances passed to the framework entry.
	// Frameworks with multiple work prototypes must flatten the slices
	// in parameter order when calling the variadic setup method.
	WorkArgs bool `json:"work_args,omitempty"`

	// Project and the attach statements from Bind use s for the script
	// receiver and raw for its host handle. Bind runs once per work class.
	Project string                                  `json:"-"`
	Bind    func(Class) (attach, copyFields string) `json:"-"`

	// CloneFlag names a boolean field on each work class's embedded base.
	// When set, attach must store cloned in the flag and register fork.
	// Calling fork(handle) copies *s into next, runs copyFields, then binds
	// the copy to handle. Its Main skips the initial XGo_Init call.
	CloneFlag string `json:"clone_flag,omitempty"`
}

// Source is the declaration callback for Host.WithClasses.
func (l ClassLifecycle) Source(c *Classes) (string, error) {
	return c.LifecycleSource(l)
}

func (l ClassLifecycle) binding(c Class, project bool, plan *dynamic.ClassPlan) (attach, copies string) {
	meta := dynamic.Class{Name: c.Name, Base: c.Base, MethodOnly: c.methodOnly, CanClone: !project && l.CloneFlag != ""}
	args, copies := l.Fields.bindings(c, &meta, plan != nil)
	if plan != nil {
		if project {
			plan.Root = meta
		} else {
			plan.Works = append(plan.Works, meta)
		}
	}
	if l.Register == "" {
		if project {
			return l.Project, ""
		}
		return l.Bind(c)
	}
	main, extra, fork := "func(){s.Main()}", "", "nil"
	if project {
		main = "func(){s." + l.ProjectMain + "()}"
	} else {
		if meta.MethodOnly {
			main = "nil"
		}
		if meta.CanClone {
			extra, fork = ",cloned", "fork"
		}
	}
	return fmt.Sprintf("s.%s.%s(raw%s)\n%s(raw,s,%s,%s%s)", c.Base, l.Attach, extra, l.Register, main, fork, args), copies
}

// EntrySource generates the framework entry point that calls the setup method
// after XGo has assigned work instances to the project. It can be included in
// the framework's SourcePackage alongside its base types.
func (l ClassLifecycle) EntrySource(base string) (string, error) {
	if !validName(base) {
		return "", fmt.Errorf("xgo: invalid project base %q", base)
	}
	if _, err := l.prepare(); err != nil {
		return "", err
	}
	params, args := "", ""
	if l.WorkArgs {
		params, args = "...any", "work..."
	}
	return fmt.Sprintf("func XGot_%s_Main(root interface{%s(%s)}, work ...any){root.%s(%s)}\n", base, l.Setup, params, l.Setup, args), nil
}

// prepare validates both sides of the lifecycle and resolves the optional
// launcher once, before the generated main or its class methods are edited.
func (l *ClassLifecycle) prepare() (ast.Expr, error) {
	if l.Register != "" {
		l.Setup = cmp.Or(l.Setup, "XgoSetup")
	}
	if !validName(l.Setup) || l.New == "" {
		return nil, fmt.Errorf("xgo: class lifecycle requires a setup method and project factory")
	}
	if l.CloneFlag != "" && !validName(l.CloneFlag) {
		return nil, fmt.Errorf("xgo: invalid clone flag %q", l.CloneFlag)
	}
	if l.Factory == "" && (l.Native != "" || l.Launch != "") {
		return nil, fmt.Errorf("xgo: Native and Launch require a project Factory")
	}
	if l.Factory != "" {
		l.Native = cmp.Or(l.Native, "XgoNative")
		if !validName(l.Factory) || !validName(l.Native) {
			return nil, fmt.Errorf("xgo: invalid project factory or native method")
		}
	}
	launch, err := lifecycleLauncher(l.Launch)
	if err != nil {
		return nil, err
	}
	if l.Register == "" {
		if l.Fields != nil || l.ProjectMain != "" || l.Attach != "" {
			return nil, fmt.Errorf("xgo: field registration and attachment require Register")
		}
		return launch, nil
	}
	if l.Project != "" || l.Bind != nil {
		return nil, fmt.Errorf("xgo: Register conflicts with custom Project or Bind")
	}
	l.Attach = cmp.Or(l.Attach, "XgoAttach")
	l.ProjectMain = cmp.Or(l.ProjectMain, "MainEntry")
	if !validName(l.Attach) || !validName(l.ProjectMain) {
		return nil, fmt.Errorf("xgo: invalid class attach or project entry method")
	}
	if l.Fields != nil {
		for name, field := range l.Fields.Named {
			if !validName(field.Pointer) || field.Clone != "" && !validName(field.Clone) {
				return nil, fmt.Errorf("xgo: invalid class field methods for %q", name)
			}
		}
	}
	return launch, nil
}

func lifecycleLauncher(value string) (ast.Expr, error) {
	if value == "" {
		return nil, nil
	}
	name, method, qualified := strings.Cut(value, ".")
	if !validName(name) || qualified && !validName(method) {
		return nil, fmt.Errorf("xgo: invalid project launcher %q", value)
	}
	launch := ast.Expr(ast.NewIdent(name))
	if qualified {
		launch = &ast.SelectorExpr{X: launch, Sel: ast.NewIdent(method)}
	}
	return launch, nil
}

// LifecycleSource emits declarations for WithClasses. For hosts with their
// own construction and copying rules, MountSource emits only the wiring.
func (c *Classes) LifecycleSource(l ClassLifecycle) (string, error) {
	return l.source(c, nil)
}

func (l ClassLifecycle) source(c *Classes, plan *dynamic.ClassPlan) (string, error) {
	launch, err := l.prepare()
	if err != nil {
		return "", err
	}
	entry := c.Root.project
	args := ""
	if l.WorkArgs {
		if entry == nil || entry.workArgs == nil {
			return "", fmt.Errorf("xgo: cannot identify work arguments to XGot_%s_Main", c.Root.Base)
		}
		c = &Classes{Root: c.Root, Instances: entry.workArgs, Groups: c.Groups}
		args = "xgoWork ...any"
	}
	if len(c.Instances) != 0 && (l.Lookup == "" || l.Bind == nil && l.Register == "") {
		return "", fmt.Errorf("xgo: work classes require Lookup and either Bind or Register")
	}
	// A custom Bind can reference cloned even without installing a fork.
	var cloneParam, original string
	if l.Register == "" || l.CloneFlag != "" {
		cloneParam, original = ", cloned bool", ",false"
	}
	m := ClassMount{
		Lookup: func(name string) string { return fmt.Sprintf("%s(raw,%q)", l.Lookup, name) },
		Attach: func(item, handle string) string { return fmt.Sprintf("%s.xgoMount(%s%s)", item, handle, original) },
	}
	if l.Group != "" {
		m.Group = func(g ClassGroup, reset, put string) string {
			return fmt.Sprintf("%s(raw,%q,%q,%s,%s)", l.Group, g.Field, g.Class, reset, put)
		}
	}
	setup, err := c.mountSource("s", m, l.WorkArgs)
	if err != nil {
		return "", err
	}
	if err := l.launch(c, launch); err != nil {
		return "", err
	}
	if plan != nil {
		plan.Source = true
		plan.Works = make([]dynamic.Class, 0, len(c.Instances))
		plan.Groups = slices.Clone(c.Groups)
		plan.Factory = l.Factory
		plan.CustomMain = entry != nil && entry.custom
		plan.WorkArgs = l.WorkArgs
	}
	var code strings.Builder
	if l.Factory != "" {
		fmt.Fprintf(&code, "func %s() any {s:=new(%s);s.Main();return s.%s.%s()}\n", l.Factory, c.Root.Name, c.Root.Base, l.Native)
	}
	names := make([]string, len(c.Instances))
	for i, work := range c.Instances {
		names[i] = strconv.Quote(work.Name)
		attach, copyFields := l.binding(work, false, plan)
		fmt.Fprintf(&code, "func(s *%s) xgoMount(raw any%s) {\n", work.Name, cloneParam)
		if l.CloneFlag != "" {
			work.guardClone(l.CloneFlag)
			fmt.Fprintf(&code, "fork:=func(child any){next:=*s\n%s\nnext.xgoMount(child,true)}\n", copyFields)
		}
		fmt.Fprintf(&code, "%s\n}\n", attach)
	}
	fmt.Fprintf(&code, "func(s *%s) %s(%s){\n", c.Root.Name, l.Setup, args)
	project, _ := l.binding(c.Root, true, plan)
	if project != "" || setup != "" {
		code.WriteString("raw := ")
	}
	fmt.Fprintf(&code, "%s(%s)\n%s\n%s\n}\n", l.New, strings.Join(names, ","), project, setup)
	return code.String(), nil
}

func (l ClassLifecycle) launch(c *Classes, launch ast.Expr) error {
	entry := c.Root.project
	if launch != nil && (entry == nil || !entry.custom) {
		if entry == nil || entry.call == nil {
			return fmt.Errorf("xgo: cannot launch project: expected generated main with new(%s).Main()", c.Root.Name)
		}
		entry.call.Fun = launch
		entry.call.Args = []ast.Expr{&ast.CallExpr{Fun: ast.NewIdent(l.Factory)}}
	}
	return nil
}

func (c Class) guardClone(flagName string) {
	c.GuardInitializer(func(recv *ast.Ident) ast.Expr {
		base := &ast.SelectorExpr{X: recv, Sel: ast.NewIdent(c.Base)}
		flag := &ast.SelectorExpr{X: base, Sel: ast.NewIdent(flagName)}
		return &ast.UnaryExpr{Op: token.NOT, X: flag}
	})
}
