package xgo

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/types"
	"slices"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/internal/typecheck"
	"github.com/joeykchen/ixgo2/xgo/dynamic"
	"github.com/joeykchen/ixgo2/xgofront"
)

// WithClasses returns a host that discovers the project's typed classes
// before compiling. declare may guard initializers and return Go declarations
// without a package clause or imports. Its type information is valid only
// during the call. Compile reuses the host's export cache across edits.
// Cached lowering and class hooks are serialized, so declare must not
// reenter Compile on the same host. Compiler options may run concurrently.
// CompileFS and CompileAST run declare
// on their own trees. A nil callback disables class preparation.
func (h Host) WithClasses(declare func(*Classes) (string, error)) Host {
	h.classes = nil
	if declare != nil {
		h.classes = newClassHost(false, func(c *Classes, _ *dynamic.ClassPlan) (string, error) {
			return declare(c)
		})
	}
	return h
}

// WithLifecycle installs lifecycle declarations for class projects. The
// same host also accepts plain scripts, which skip class discovery and
// still pass through OnSource with nil type information.
func (h Host) WithLifecycle(l ClassLifecycle) Host {
	h.classes = newClassHost(true, l.source)
	return h
}

func newClassHost(projectOnly bool, declare func(*Classes, *dynamic.ClassPlan) (string, error)) *classHost {
	return &classHost{projectOnly: projectOnly, declare: declare}
}

type classHost struct {
	projectOnly bool
	cache       xgofront.ExportCache
	declare     func(*Classes, *dynamic.ClassPlan) (string, error)
	checks      typecheck.DeclarationCache
}

// detach runs inside WithAST. XGo adds overloads to imported packages, so
// the backend shares only read-only declarations that XGo never sees.
func (h *classHost) detach(src *xgofront.Source, declarations map[string]string) error {
	src.Imports = nil
	check := h.checks.Imports(nil, declarations, nil)
	for path := range src.Declarations {
		pkg, err := check(path)
		if err != nil {
			return err
		}
		src.Declarations[path] = pkg
	}
	return nil
}

// prepareSource keeps the original type facts local to the OnSource hook.
// Declaring new classes or guarding initializers invalidates those facts.
func (h Host) prepareSource(src *xgofront.Source, plan *dynamic.ClassPlan) error {
	var classes *Classes
	var info *types.Info
	if h.classes != nil && (src.Project != nil || !h.classes.projectOnly) {
		var err error
		classes, info, err = discoverClasses(src, src.Project, h.OnSource != nil)
		if err != nil {
			return err
		}
	}
	if h.OnSource != nil {
		if err := h.OnSource(src, info); err != nil {
			return err
		}
	}
	if classes == nil {
		if plan != nil {
			return fmt.Errorf("xgo: expected a class project")
		}
		return nil
	}
	code, err := h.classes.declare(classes, plan)
	if err != nil || code == "" {
		return err
	}
	file, err := parser.ParseFile(src.Fset, "xgo_classes.go", "package "+src.File.Name.Name+"\n"+code, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	if len(file.Imports) > 0 {
		return fmt.Errorf("xgo: class declarations cannot add imports")
	}
	src.File.Decls = append(src.File.Decls, file.Decls...)
	return nil
}

// Classes describes a checked XGo project in declaration order. The metadata
// belongs to the source and must not outlive an ExportCache.WithAST callback.
type Classes struct {
	Root      Class
	Instances []Class
	Groups    []ClassGroup
}

// Class records a script type, its framework base and its non-embedded,
// non-blank fields. The fields retain the package's original type identities.
type Class struct {
	Name, Base string
	Fields     []*types.Var
	main       *ast.FuncDecl
	methodOnly bool          // discovered work with no entry of its own
	project    *projectEntry // root only
}

// A user-defined main must keep control of startup, even if its body
// happens to match XGo's synthetic project entry exactly.
type projectEntry struct {
	call     *ast.CallExpr
	custom   bool
	workArgs []Class
}

// ClassGroup is a root field of type []*Class, independent of its singleton.
type ClassGroup = dynamic.ClassGroup

// DiscoverClasses matches local project types against the framework package
// and work classes from Config.ClassInfo. It does not run constructors or
// change XGo's field assignments. Only same-named *T fields are singletons.
func DiscoverClasses(src *xgofront.Source, project *modfile.Project) (*Classes, error) {
	classes, _, err := discoverClasses(src, project, false)
	return classes, err
}

// Embedded work types are fields of the root. Only the generated launch
// and Main declarations need identifier resolution in that case.
func checkClassSource(src *xgofront.Source, full bool) (*types.Package, *types.Info, error) {
	if full {
		return src.Check()
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	pkg, err := src.CheckInfo(info)
	return pkg, info, err
}

func discoverClasses(src *xgofront.Source, project *modfile.Project, sourceHook bool) (*Classes, *types.Info, error) {
	if project == nil || project.Class == "" || len(project.PkgPaths) == 0 {
		return nil, nil, fmt.Errorf("xgo: missing project class or package")
	}
	workArgs := slices.ContainsFunc(project.Works, func(w *modfile.Class) bool { return w != nil && !w.Embedded })
	pkg, info, err := checkClassSource(src, sourceHook || workArgs)
	if err != nil {
		return nil, nil, err
	}
	className := project.Class
	if src.Project != nil && src.Project.Class == className && src.ProjectClass != "" {
		className = src.ProjectClass
	}
	root, ok := pkg.Scope().Lookup(className).(*types.TypeName)
	if !ok {
		return nil, nil, fmt.Errorf("xgo: missing project class %q", className)
	}
	st, ok := root.Type().Underlying().(*types.Struct)
	if !ok {
		return nil, nil, fmt.Errorf("xgo: invalid project class %q", className)
	}

	var entry projectEntry
	mains := make(map[types.Type]*ast.FuncDecl)
	for _, file := range src.Files() {
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			switch {
			case fn.Recv == nil && fn.Name.Name == "main":
				// XGo strips line directives only from its generated main.
				entry.custom = fn.Doc != nil || fn.Pos().IsValid() || fn.Name.Pos().IsValid()
				if !entry.custom {
					entry.call = projectLaunch(fn, info, root)
				}
			case fn.Recv != nil && fn.Name.Name == "Main":
				method := info.Defs[fn.Name].(*types.Func)
				if named := classTarget(method.Signature().Recv().Type()); named != nil {
					mains[named] = fn
				}
			}
		}
	}
	classes := &Classes{Root: Class{
		Name: className, Base: project.Class, Fields: fields(st),
		main: mains[types.Unalias(root.Type())], project: &entry,
	}}

	// A singleton, groups and entry arguments can all refer to the same
	// work type. Resolve it once, using its identity rather than its spelling.
	known := make(map[*types.Named]Class)
	workClass := func(t types.Type) Class {
		named := classTarget(t)
		if named == nil || named.Obj().Pkg() != pkg || named.TypeArgs().Len() != 0 {
			return Class{}
		}
		if work, ok := known[named]; ok {
			return work
		}
		record, ok := named.Underlying().(*types.Struct)
		if !ok {
			return Class{}
		}
		base := workBase(record, project)
		if base == "" {
			return Class{}
		}
		work := Class{Name: named.Obj().Name(), Base: base, Fields: fields(record), main: mains[named]}
		if work.main == nil {
			// A promoted framework entry is valid. Calling the owning
			// project's Main here would recursively launch the project.
			method, _, _ := types.LookupFieldOrMethod(named, true, nil, "Main")
			fn, _ := method.(*types.Func)
			work.methodOnly = fn == nil || classTarget(fn.Signature().Recv().Type()) == types.Unalias(root.Type())
		}
		known[named] = work
		return work
	}
	for field := range st.Fields() {
		if field.Name() == "_" {
			continue
		}
		if group, ok := types.Unalias(field.Type()).(*types.Slice); ok {
			if work := workClass(group.Elem()); work.Name != "" {
				classes.Groups = append(classes.Groups, ClassGroup{Field: field.Name(), Class: work.Name})
			}
		} else if work := workClass(field.Type()); work.Name == field.Name() {
			classes.Instances = append(classes.Instances, work)
		}
	}
	if workArgs {
		entry.workArgs = projectWorkArgs(classes.Root.main, project, info, workClass)
	}
	return classes, info, nil
}

// selectorCall matches a direct call statement of the form x.name(...).
func selectorCall(stmt ast.Stmt, name string) (*ast.CallExpr, *ast.SelectorExpr) {
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return nil, nil
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok {
		return nil, nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return nil, nil
	}
	return call, sel
}

// A non-embedded work class has no corresponding root field. Read the
// types of the exact instances passed to the framework, in argument order.
// A nil result means the entry was unrecognized, distinct from no work.
func projectWorkArgs(fn *ast.FuncDecl, project *modfile.Project, info *types.Info, resolve func(types.Type) Class) []Class {
	if fn == nil || fn.Body == nil || len(fn.Body.List) == 0 {
		return nil
	}
	call, sel := selectorCall(fn.Body.List[len(fn.Body.List)-1], "XGot_"+project.Class+"_Main")
	if call == nil || call.Ellipsis.IsValid() || len(call.Args) == 0 {
		return nil
	}
	entry, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok || entry.Pkg() == nil || entry.Pkg().Path() != project.PkgPaths[0] {
		return nil
	}
	args := make([]Class, 0, len(call.Args)-1)
	sig := entry.Signature()
	for i, arg := range call.Args[1:] {
		items := []ast.Expr{arg}
		if !sig.Variadic() {
			if _, grouped := sig.Params().At(i + 1).Type().Underlying().(*types.Slice); grouped {
				var ok bool
				items, ok = workGroup(fn.Body.List, arg, info)
				if !ok {
					return nil
				}
			}
		}
		for _, item := range items {
			work := resolve(info.TypeOf(item))
			if work.Name == "" {
				return nil
			}
			args = append(args, work)
		}
	}
	return args
}

// XGo places each prototype's instances in a local slice. Follow the
// variable's definition, without depending on generated identifier names.
func workGroup(body []ast.Stmt, arg ast.Expr, info *types.Info) ([]ast.Expr, bool) {
	id, ok := arg.(*ast.Ident)
	if !ok {
		return nil, false
	}
	obj := info.Uses[id]
	if obj == types.Universe.Lookup("nil") {
		return nil, true
	}
	for _, stmt := range body {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			continue
		}
		name, ok := assign.Lhs[0].(*ast.Ident)
		if ok && obj != nil && info.Defs[name] == obj {
			if lit, ok := assign.Rhs[0].(*ast.CompositeLit); ok {
				return lit.Elts, true
			}
		}
	}
	return nil, false
}

// projectLaunch recognizes only the generated new(Root).Main() call. In
// particular, a shadowed new or a promoted framework method must not launch.
func projectLaunch(fn *ast.FuncDecl, info *types.Info, root *types.TypeName) *ast.CallExpr {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return nil
	}
	call, sel := selectorCall(fn.Body.List[0], "Main")
	if call == nil || call.Lparen.IsValid() || len(call.Args) != 0 {
		return nil
	}
	method, ok := info.Uses[sel.Sel].(*types.Func)
	if !ok || method.Signature().Recv() == nil || classTarget(method.Signature().Recv().Type()) != types.Unalias(root.Type()) {
		return nil
	}
	alloc, ok := sel.X.(*ast.CallExpr)
	if !ok || alloc.Lparen.IsValid() || len(alloc.Args) != 1 {
		return nil
	}
	builtin, _ := alloc.Fun.(*ast.Ident)
	typ, _ := alloc.Args[0].(*ast.Ident)
	if info.Uses[builtin] != types.Universe.Lookup("new") || info.Uses[typ] != root {
		return nil
	}
	return call
}

// classTarget resolves *T in both method receivers and root fields.
func classTarget(t types.Type) *types.Named {
	ptr, ok := types.Unalias(t).(*types.Pointer)
	if !ok {
		return nil
	}
	named, _ := types.Unalias(ptr.Elem()).(*types.Named)
	return named
}

func fields(st *types.Struct) []*types.Var {
	var out []*types.Var
	for f := range st.Fields() {
		if !f.Embedded() && f.Name() != "_" {
			out = append(out, f)
		}
	}
	return out
}

func workBase(st *types.Struct, project *modfile.Project) string {
	for f := range st.Fields() {
		if !f.Embedded() {
			continue
		}
		t := types.Unalias(f.Type())
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		base, ok := t.(*types.Named)
		if !ok || base.Obj().Pkg() == nil || base.Obj().Pkg().Path() != project.PkgPaths[0] {
			continue
		}
		for _, work := range project.Works {
			if work != nil && work.Class == base.Obj().Name() {
				return f.Name()
			}
		}
	}
	return ""
}

// GuardInitializer wraps only a leading receiver.XGo_Init() in Main. Hosts
// restoring an existing instance can skip initialization while running Main.
// The callback receives a fresh identifier for the actual receiver.
func (c Class) GuardInitializer(condition func(receiver *ast.Ident) ast.Expr) {
	fn := c.main
	if fn == nil || fn.Body == nil || len(fn.Body.List) == 0 {
		return
	}
	first := fn.Body.List[0]
	call, sel := selectorCall(first, "XGo_Init")
	if call == nil || len(call.Args) != 0 {
		return
	}
	id, ok := sel.X.(*ast.Ident)
	names := fn.Recv.List[0].Names
	if !ok || len(names) != 1 || names[0].Name != id.Name {
		return
	}
	fn.Body.List[0] = &ast.IfStmt{Cond: condition(ast.NewIdent(id.Name)), Body: &ast.BlockStmt{List: []ast.Stmt{first}}}
}
