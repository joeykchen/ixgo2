package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/stdlib"
	"github.com/joeykchen/ixgo2/runtime"
)

// Only trusted, bounded library leaf functions may hold a task's turn
// across a scheduler quantum. A user package name cannot enable this.
func (c *compiler) declaredFunction(obj *types.Func, pos token.Pos) engine.Reg {
	id := c.addFunction(obj.Name(), pos)
	path := obj.Pkg().Path()
	// ScopedExit also needs an unambiguous name when a source package
	// is linked again from bytecode without execution tracing.
	if c.qualifyNames || path != scriptPath && obj.Signature().Recv() == nil {
		c.p.Funcs[id].Qualified = traceName(obj)
	}
	c.p.Funcs[id].Atomic = path == "sync/atomic" ||
		path == "sync" && (obj.Name() == "Add" || obj.Name() == "claim") ||
		path == "runtime" && (obj.Name() == "GOMAXPROCS" || obj.Name() == "function")
	return id
}

// IsReservedPackage reports whether path is unavailable for a SourcePackage.
// BuiltinNames separately identifies symbols already provided by the runtime.
func IsReservedPackage(name string) bool {
	return name == "" || name == scriptPath || name == "unsafe" || stdlib.Reserved(name)
}

func validateSourceName(name string) error {
	if IsReservedPackage(name) {
		return fmt.Errorf("invalid or reserved source package %q", name)
	}
	return nil
}

// Each compilation consumes sources and overrides from its own view. Clone
// the host table only on the first removal, even with many source packages.
type compileBindings struct {
	nativeName func(string) string
	hosts      runtime.Bindings
	sources    map[string]runtime.SourcePackage
	handles    map[string]map[string]nativeType
	exposed    []*types.Package
	owned      bool
	nativeData bool
}

func (b *compileBindings) remove(name string) {
	if !b.owned {
		b.hosts = maps.Clone(b.hosts)
		b.owned = true
	}
	delete(b.hosts, name)
}

func (b *compileBindings) addSource(name string, files runtime.SourcePackage) {
	if b.sources == nil {
		b.sources = make(map[string]runtime.SourcePackage)
	}
	b.sources[name] = files
}

func (b *compileBindings) externalSource(name string, opt Options, unit *unitBindings) (runtime.SourcePackage, error) {
	var src runtime.SourcePackage
	var err error
	if opt.moduleSource != nil {
		src, unit.assets, err = opt.moduleSource(name)
		if src != nil && unit.assets != nil {
			unit.goVersion = opt.module.Version(name)
		}
	}
	if src == nil && err == nil && opt.ImportSource != nil {
		src, unit.assets, err = opt.ImportSource(name)
	}
	if err != nil {
		return nil, fmt.Errorf("import %q: %w", name, err)
	}
	return src, nil
}

// Normalizing direct methods and scoped exits preserves explicit type
// declarations. Collect them before removing adapters from the host view.
func (b *compileBindings) splitSources(declared *hostabi.BindingTypes) error {
	for name, value := range b.hosts {
		switch v := value.(type) {
		case runtime.NativeRecord:
			if w := declared.Add(name, v); w != nil {
				if err := w.Validate(name); err != nil {
					return err
				}
			}
			if err := b.addNativeType(name, nativeType{record: &v}); err != nil {
				return err
			}
		case runtime.NativeHandle:
			if err := b.addNativeType(name, nativeType{NativeHandle: v}); err != nil {
				return err
			}
		case runtime.SourcePackage:
			if err := validateSourceName(name); err != nil {
				return err
			}
			b.addSource(name, v)
		default:
			w := declared.Add(name, value)
			if w == nil {
				continue
			}
			if err := w.Validate(name); err != nil {
				return err
			}
			if v := w.Declaration; v != nil {
				if err := b.addNativeType(name, nativeType{value: v}); err != nil {
					return err
				}
				w.Declaration = nil
			}
		}
		b.remove(name)
	}
	return nil
}

func (b *compileBindings) addNativeType(name string, t nativeType) error {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || !token.IsIdentifier(name[i+1:]) || name[i+1:] == "_" {
		return fmt.Errorf("invalid native handle %q", name)
	}
	if b.handles == nil {
		b.handles = make(map[string]map[string]nativeType)
	}
	path := name[:i]
	if b.handles[path] == nil {
		if err := validateSourceName(path); err != nil {
			return err
		}
		b.handles[path] = make(map[string]nativeType)
	}
	b.handles[path][name[i+1:]] = t
	return nil
}

func (b *compileBindings) sourceBinding(name string) (runtime.SourcePackage, bool, bool) {
	src, ok := b.sources[name]
	return src, ok, ok || b.handles[name] != nil || IsReservedPackage(name)
}

func (b *compileBindings) rememberSource(name string, src runtime.SourcePackage) bool {
	if src == nil {
		return false
	}
	b.addSource(name, src)
	return true
}

// Only the interpreter's embedded source receives private adapters.
// An explicit package with the same path keeps its own declarations.
type unitBindings struct {
	handles     map[string]nativeType
	goVersion   string
	overrides   map[*ast.FuncDecl]any
	assets      fs.FS
	builtin     bool
	lazy        bool
	allowUnused bool
}

type sourceUnit = gofront.Package[unitBindings]

// Explicit files win even when empty. Only a module directory carries the
// module's language version. The other loaders can provide their own assets.
func (b *compileBindings) source(name string, opt Options, unit *unitBindings) (runtime.SourcePackage, bool, error) {
	if src, ok, handled := b.sourceBinding(name); handled {
		unit.lazy = ok
		return src, ok, nil
	}
	src, err := b.externalSource(name, opt, unit)
	if err != nil {
		return nil, false, err
	}
	return src, b.rememberSource(name, src), nil
}

func (b *compileBindings) loadUnit(fset *token.FileSet, name string, opt Options) (*sourceUnit, error) {
	var bindings unitBindings
	src, user, err := b.source(name, opt, &bindings)
	if err != nil {
		return nil, err
	}
	patchFiles, patched := opt.Patches[name]
	if !user {
		if patched {
			return nil, fmt.Errorf("patch requires a source package for %q", name)
		}
		lib := stdlib.Source(name)
		if lib == "" {
			return nil, nil // Native-only import.
		}
		bindings = unitBindings{builtin: true}
		src = runtime.SourcePackage{packageName(name) + ".go": lib}
	}
	u, err := gofront.Parse[unitBindings](fset, name, src, standard[name] != nil)
	if err != nil {
		return nil, err
	}
	if patched {
		if err := u.AddPatch(fset, patchFiles); err != nil {
			return nil, err
		}
	}
	// Explicit hosts keep precedence when the standard library gains
	// a default implementation of an already registered symbol.
	bindings.handles = b.handles[name]
	bindings.overrides = b.overrides(u.Files, name+".")
	u.Bindings = bindings
	return u, nil
}

func importPath(imp *ast.ImportSpec) string {
	path, _ := strconv.Unquote(imp.Path.Value)
	return path
}

func packageName(importedPath string) string { return path.Base(importedPath) }

func importName(imp *ast.ImportSpec) string {
	if imp.Name != nil {
		return imp.Name.Name
	}
	return packageName(importPath(imp))
}

// Resolve file-local package names before type checking. A shadowed alias
// or dot import may conservatively retain finalizer support. The REPL checks
// a standalone expression separately from its file.
func usesFinalizers(files []*ast.File, step *replStep) bool {
	for _, file := range files {
		for _, imp := range file.Imports {
			if importPath(imp) != "runtime" {
				continue
			}
			name := importName(imp)
			if name == "_" {
				continue
			}
			if finalizerReference(file, name) || step != nil && step.expr != nil && finalizerReference(step.expr, name) {
				return true
			}
		}
	}
	return false
}

func finalizerReference(root ast.Node, name string) bool {
	for n := range ast.Preorder(root) {
		var id *ast.Ident
		if name == "." {
			id, _ = n.(*ast.Ident)
		} else if sel, ok := n.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == name {
				id = sel.Sel
			}
		}
		if id != nil && (id.Name == "SetFinalizer" || id.Name == "AddCleanup") {
			return true
		}
	}
	return false
}

// Inspect resolved symbols, including dot imports and function values.
// A linkname can reach runtime without an ordinary use of its target.
func runtimeConstantsOnly(pkg *types.Package, info *types.Info) bool {
	if slices.Contains(pkg.Imports(), types.Unsafe) {
		return false
	}
	found := false
	for _, obj := range info.Uses {
		if obj.Pkg() == nil || obj.Pkg().Path() != "runtime" {
			continue
		}
		if _, ok := obj.(*types.Const); !ok {
			return false
		}
		found = true
	}
	return found
}

// Publish the two platform constants together, before adding user bindings.
func (b *compileBindings) bindTarget(imports runtime.Bindings, target Target) error {
	if _, ok := imports["runtime.GOOS"]; !ok {
		return nil
	}
	for _, symbol := range []struct{ name, value string }{
		{"runtime.GOOS", target.GOOS}, {"runtime.GOARCH", target.GOARCH},
	} {
		if value, bound := b.hosts[symbol.name]; bound && value != symbol.value {
			return fmt.Errorf("binding %s conflicts with target %s/%s", symbol.name, target.GOOS, target.GOARCH)
		}
		imports[symbol.name] = symbol.value
	}
	return nil
}

// Size the table for the selected standard packages and likely visible host
// names. addBindings still validates every override and unrelated package.
func (b *compileBindings) importCapacity(reached map[string]bool, predefined []runtime.Bindings) int {
	size := 0
	for _, entries := range predefined {
		size += len(entries)
	}
	for name := range b.hosts {
		if dot := strings.LastIndexByte(name, '.'); dot <= 0 || reached[name[:dot]] {
			size++
		}
	}
	return size
}

// Resolve only the reachable packages. Static adapters are ready before
// type checking, including those used inside a library's own source.
func (c *compiler) registerLibraries(files []*ast.File, pkg *types.Package, b *compileBindings, opt Options) (libraries, error) {
	var predefined []runtime.Bindings
	reached := make(map[string]bool)
	pending, err := gofront.Resolve(files, opt.initImports, reached, func(name string) (*sourceUnit, error) {
		if entries := standard[name]; len(entries) != 0 {
			predefined = append(predefined, entries)
		}
		return b.loadUnit(c.p.Files, name, opt)
	})
	if err != nil {
		return nil, err
	}
	imports := make(runtime.Bindings, b.importCapacity(reached, predefined))
	for _, entries := range predefined {
		maps.Copy(imports, entries)
	}
	// An imported constructor can allocate an object finalized elsewhere.
	// Choose its representation before lowering any package.
	libs := make(libraries, len(pending))
	c.weakPointers = pending["weak"] != nil
	hasRuntime := pending["runtime"] != nil
	// Initialization-only imports have no typed uses to inspect.
	keepTracing := !hasRuntime || c.step != nil || c.weakPointers || slices.Contains(opt.initImports[""], "runtime")
	c.p.Finalizers = hasRuntime && usesFinalizers(files, c.step)
	for name, u := range pending {
		libs[name] = types.NewPackage(name, u.Files[0].Name.Name)
		keepTracing = keepTracing || slices.Contains(opt.initImports[name], "runtime")
		if hasRuntime && !c.p.Finalizers {
			c.p.Finalizers = usesFinalizers(u.Files, nil) || usesFinalizers(u.Patch, nil)
		}
	}
	if c.p.Finalizers {
		imports["runtime.GC"] = controlOp(engine.OpGC)
	}
	if err := b.bindTarget(imports, opt.Target); err != nil {
		return nil, err
	}
	names := libs.addBindings(imports, b.hosts, reached)
	if err := c.collectMethods(imports, b.sources); err != nil {
		return nil, err
	}
	if err := c.register(pkg, libs, imports, b, names, reached); err != nil {
		return nil, err
	}
	// A pure native package has no source unit. Declare its layouts after
	// registration so the methods can resolve their host adapters.
	for _, path := range slices.Sorted(maps.Keys(b.handles)) {
		if !reached[path] || pending[path] != nil {
			continue
		}
		lib := libs.ensure(path, reached, b.nativeName)
		if !token.IsIdentifier(lib.Name()) || lib.Name() == "_" {
			return nil, fmt.Errorf("invalid native package name %q for %q", lib.Name(), path)
		}
		checker := types.NewChecker(nil, c.p.Files, lib, nil)
		if err := c.declareHandles(checker, lib, b.handles[path]); err != nil {
			return nil, err
		}
	}
	for name, lib := range libs {
		if pending[name] == nil {
			lib.MarkComplete()
		}
	}
	// Retain runtime names independently of the tracing needed for dynamic uses.
	c.qualifyNames = libs["runtime"] != nil
	// A host alias of reflect.TypeOf also exposes dynamic method sets.
	reflection := libs["reflect"] != nil || c.localTypes != nil
	c.p.Tracing = c.qualifyNames && (keepTracing || c.p.Finalizers || reflection)
	c.inputs.full = c.step != nil || c.p.Symbols != nil || reflection
	// Structural arguments use the same type views as script reflection.
	c.reflection.requested.address = b.nativeData
	c.reflection.requested.field = b.nativeData || libs["fmt"] != nil
	c.reflection.requested.signature = c.p.Finalizers
	if libs["reflect"] != nil || c.reflection.requested.field || c.p.Finalizers {
		c.localTypes = make(map[*types.TypeName]localType)
	}
	return libs, pending.Visit(func(u *sourceUnit) error {
		if err := c.compileLibrary(libs, u); err != nil {
			return err
		}
		checked := libs[u.Path]
		// Symbol publication allocates IDs. Keep the graph's stable order
		// and publish only user packages that actually reached this stage.
		if !u.Bindings.builtin && (c.p.Symbols != nil || c.step != nil) {
			b.exposed = append(b.exposed, checked)
		}
		if opt.CheckSource != nil {
			return opt.CheckSource(checked)
		}
		return nil
	})
}

func (c *compilation) compileLibrary(libs libraries, u *sourceUnit) error {
	name := u.Path
	bindings := u.Bindings
	for layer, files := range [][]*ast.File{u.Files, u.Patch} {
		if len(files) == 0 {
			continue
		}
		lib := libs[name]
		if layer > 0 || standard[name] != nil {
			// Keep the previous scope visible to self-imports during checking.
			lib = gofront.Extend(lib)
		}
		if err := c.compileUnit(libs, lib, files, bindings); err != nil {
			return err
		}
		bindings.overrides = nil // A patch is a separate package layer.
		bindings.handles = nil
		libs[name] = lib
	}
	return nil
}

// BuiltinNames lists the exported package symbols available without
// additional bindings. Exporters can skip them before emitting adapters.
// Names are returned in lexical order and belong to the caller.
func BuiltinNames(path string) []string {
	var names []string
	add := func(name string) {
		if token.IsExported(name) {
			names = append(names, name)
		}
	}
	for name := range standard[path] {
		add(strings.TrimPrefix(name, path+"."))
	}
	if src := stdlib.Source(path); src != "" {
		files, err := gofront.ParseFiles(token.NewFileSet(), path, runtime.SourcePackage{"builtin.go": src})
		if err != nil {
			panic(err)
		}
		for _, d := range files[0].Decls {
			builtinDeclNames(d, add)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Only package declarations are visible to an importer.
func builtinDeclNames(decl ast.Decl, add func(string)) {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil {
			add(d.Name.Name)
		}
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				add(s.Name.Name)
			case *ast.ValueSpec:
				for _, id := range s.Names {
					add(id.Name)
				}
			}
		}
	}
}
