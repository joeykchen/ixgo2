package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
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
	if c.p.Tracing || path != scriptPath && obj.Signature().Recv() == nil {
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

// Each compilation consumes sources and overrides from its own view. Clone
// the host table only on the first removal, even with many source packages.
type compileBindings struct {
	hosts      runtime.Bindings
	sources    map[string]runtime.SourcePackage
	exposed    []*types.Package
	owned      bool
	nativeData bool
}

func (b *compileBindings) ownHosts() {
	if b.owned {
		return
	}
	b.hosts = maps.Clone(b.hosts)
	b.owned = true
}

func (b *compileBindings) remove(name string) {
	b.ownHosts()
	delete(b.hosts, name)
}

func (b *compileBindings) addSource(name string, files runtime.SourcePackage) {
	b.ensureSources()[name] = files
}

func (b *compileBindings) ensureSources() map[string]runtime.SourcePackage {
	if b.sources == nil {
		b.sources = make(map[string]runtime.SourcePackage)
	}
	return b.sources
}

func (b *compileBindings) splitSources() error {
	for name, value := range b.hosts {
		files, ok := value.(runtime.SourcePackage)
		if !ok {
			continue
		}
		if IsReservedPackage(name) {
			return fmt.Errorf("invalid or reserved source package %q", name)
		}
		if b.sources == nil {
			// Clone only when the first source package is found. The caller's
			// bindings map remains untouched while source packages leave the
			// host view.
			b.ownHosts()
		}
		b.addSource(name, files)
		delete(b.hosts, name)
	}
	return nil
}

// Only the interpreter's embedded source receives private adapters.
// An explicit package with the same path keeps its own declarations.
type unitBindings struct {
	goVersion   string
	overrides   map[*ast.FuncDecl]any
	assets      fs.FS
	builtin     bool
	allowUnused bool
}

type sourceUnit = gofront.Package[unitBindings]

// A module loader can also supply explicit files without a directory.
// Only filesystem imports belong to the module's language version.
func (opt Options) loadSource(name string, unit *unitBindings) (runtime.SourcePackage, error) {
	if opt.moduleSource != nil {
		src, root, err := opt.moduleSource(name)
		if src != nil || err != nil {
			unit.assets = root
			if root != nil {
				unit.goVersion = opt.module.Version(name)
			}
			return src, err
		}
	}
	if opt.ImportSource == nil {
		return nil, nil
	}
	src, root, err := opt.ImportSource(name)
	unit.assets = root
	return src, err
}

// loadUnit resolves one import using the host's explicit source, its loader,
// then the built-in library. Native-only imports have no files to compile.
func (b *compileBindings) loadUnit(fset *token.FileSet, name string, opt Options) (*sourceUnit, error) {
	var bindings unitBindings
	src, user := b.sources[name]
	if !user && !IsReservedPackage(name) {
		loaded, err := opt.loadSource(name, &bindings)
		if err != nil {
			return nil, fmt.Errorf("import %q: %w", name, err)
		}
		if loaded != nil {
			src, user = loaded, true
			b.addSource(name, src)
		}
	}
	patchFiles, patched := opt.Patches[name]
	if patched && !user {
		return nil, fmt.Errorf("patch requires a source package for %q", name)
	}
	if !user {
		lib := stdlib.Source(name)
		if lib == "" {
			return nil, nil
		}
		bindings.builtin = true
		src = runtime.SourcePackage{path.Base(name) + ".go": lib}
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
	bindings.overrides = b.overrides(u.Files, name+".")
	u.Bindings = bindings
	return u, nil
}

func importPath(imp *ast.ImportSpec) string {
	path, _ := strconv.Unquote(imp.Path.Value)
	return path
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
			name := "runtime"
			if imp.Name != nil {
				name = imp.Name.Name
			}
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

// Resolve only the reachable packages. Static adapters are ready before
// type checking, including those used inside a library's own source.
func (c *compiler) registerLibraries(files []*ast.File, pkg *types.Package, b *compileBindings, opt Options) (libraries, error) {
	libs := libraries{}
	imports := runtime.Bindings{}
	pending, err := gofront.Resolve(files, opt.initImports, func(name string) (*sourceUnit, error) {
		maps.Copy(imports, standard[name])
		return b.loadUnit(c.p.Files, name, opt)
	})
	if err != nil {
		return nil, err
	}
	for name, u := range pending {
		libs[name] = types.NewPackage(name, u.Files[0].Name.Name)
	}
	c.weakPointers = libs["weak"] != nil
	// An imported constructor can allocate the object later finalized in
	// another package. Choose its representation before lowering any package.
	if libs["runtime"] != nil {
		c.p.Finalizers = usesFinalizers(files, c.step)
		for _, u := range pending {
			if c.p.Finalizers {
				break
			}
			c.p.Finalizers = usesFinalizers(u.Files, nil) || usesFinalizers(u.Patch, nil)
		}
		if c.p.Finalizers {
			imports["runtime.GC"] = controlOp(engine.OpGC)
		}
	}
	if _, ok := imports["runtime.GOOS"]; ok {
		for _, symbol := range []struct{ name, value string }{
			{"runtime.GOOS", opt.Target.GOOS}, {"runtime.GOARCH", opt.Target.GOARCH},
		} {
			if value, bound := b.hosts[symbol.name]; bound && value != symbol.value {
				return nil, fmt.Errorf("binding %s conflicts with target %s/%s", symbol.name, opt.Target.GOOS, opt.Target.GOARCH)
			}
			imports[symbol.name] = symbol.value
		}
	}
	names := libs.addBindings(imports, b.hosts)
	if err := c.collectMethods(imports, b.sources); err != nil {
		return nil, err
	}
	if err := c.register(pkg, libs, imports, b, names); err != nil {
		return nil, err
	}
	for name, lib := range libs {
		if pending[name] == nil {
			lib.MarkComplete()
		}
	}
	c.p.Tracing = libs["runtime"] != nil
	// Structural arguments use the same type views as script reflection.
	if b.nativeData {
		c.reflection.requested.address = true
	}
	if b.nativeData || libs["fmt"] != nil {
		c.reflection.requested.field = true
	}
	if libs["reflect"] != nil || c.reflection.requested.field {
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
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					add(d.Name.Name)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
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
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// A libraryType contributes only a type to the imported scope. Aliases
// in different packages share its identity. No source or filesystem importer
// is needed at runtime, including when the interpreter runs under Wasm.
type libraryType struct{ typ types.Type }

// Script-visible library operations that need the active instance run
// in a normal call frame, also when used as function values.
type libraryFunction struct {
	sig *types.Signature
	run engine.NativeQuery
}

type importedNames struct {
	predefined map[string]runtime.Bindings
	pkgs       libraries
	named      map[reflect.Type]*types.Named
}

func newImportedNames() importedNames {
	return importedNames{pkgs: libraries{}, named: make(map[reflect.Type]*types.Named)}
}

// Resolve all reflected types in a compilation together. The internal
// scopes retain dependencies, but only explicit names enter script imports.
func (libs libraries) addBindings(dst, src runtime.Bindings) importedNames {
	var m importedNames
	for key, value := range src {
		t, ok := value.(reflect.Type)
		if !ok {
			dst[key] = value
			continue
		}
		if m.named == nil {
			m = newImportedNames()
			m.predefined = standard
		}
		dst[key] = libraryType{m.lookup(t)}
		path := t.PkgPath()
		if j := strings.LastIndexByte(key, '.'); j > 0 && key[:j] == path && libs[path] == nil {
			libs[path] = typePackage(t)
		}
	}
	m.complete()
	return m
}

func (m importedNames) complete() {
	for _, pkg := range m.pkgs {
		pkg.MarkComplete()
	}
}

// Reflect names retain the declaring package even when an import path
// ends with a version suffix or a script binds an alias in another package.
func typePackage(t reflect.Type) *types.Package {
	name, _, _ := strings.Cut(t.String(), ".")
	return types.NewPackage(t.PkgPath(), name)
}

func (m importedNames) declare(t reflect.Type) *types.Named {
	pkg := m.pkgs[t.PkgPath()]
	if pkg == nil {
		pkg = typePackage(t)
		m.pkgs[t.PkgPath()] = pkg
	}
	n := types.NewNamed(types.NewTypeName(0, pkg, t.Name(), nil), nil, nil)
	pkg.Scope().Insert(n.Obj())
	m.named[t] = n
	return n
}

// Follow only the signature and field types of explicitly exposed symbols.
// Intern a named type before reading fields that may point back to it.
func (m importedNames) lookup(t reflect.Type) types.Type {
	if t.Kind() == reflect.UnsafePointer && t.PkgPath() == "unsafe" {
		return types.Typ[types.UnsafePointer]
	}
	if n := m.named[t]; n != nil {
		return n
	}
	path := t.PkgPath()
	if path == "" {
		if obj := types.Universe.Lookup(t.Name()); obj != nil {
			return obj.Type()
		}
		if t == reflect.TypeFor[any]() {
			return types.Universe.Lookup("any").Type()
		}
		return m.underlying(t)
	}
	if v, ok := m.predefined[path][path+"."+t.Name()].(libraryType); ok {
		return v.typ
	}
	n := m.declare(t)
	n.SetUnderlying(m.underlying(t))
	return n
}

func (m importedNames) underlying(t reflect.Type) types.Type {
	switch t.Kind() {
	case reflect.Pointer:
		return types.NewPointer(m.lookup(t.Elem()))
	case reflect.UnsafePointer:
		return types.Typ[types.UnsafePointer]
	case reflect.Map:
		return types.NewMap(m.lookup(t.Key()), m.lookup(t.Elem()))
	case reflect.Chan:
		dir := types.SendRecv
		switch t.ChanDir() {
		case reflect.RecvDir:
			dir = types.RecvOnly
		case reflect.SendDir:
			dir = types.SendOnly
		}
		return types.NewChan(dir, m.lookup(t.Elem()))
	case reflect.Interface:
		methods := make([]*types.Func, t.NumMethod())
		for i := range methods {
			f := t.Method(i)
			methods[i] = types.NewFunc(0, m.pkgs[f.PkgPath], f.Name, m.signature(f.Type, nil))
		}
		return types.NewInterfaceType(methods, nil).Complete()
	case reflect.Array:
		return types.NewArray(m.lookup(t.Elem()), int64(t.Len()))
	case reflect.Slice:
		return types.NewSlice(m.lookup(t.Elem()))
	case reflect.Func:
		return m.signature(t, nil)
	case reflect.Struct:
		fields := make([]*types.Var, t.NumField())
		tags := make([]string, len(fields))
		for i := range fields {
			f := t.Field(i)
			fields[i] = types.NewField(0, m.pkgs[f.PkgPath], f.Name, m.lookup(f.Type), f.Anonymous)
			tags[i] = string(f.Tag)
		}
		return types.NewStruct(fields, tags)
	}
	if obj := types.Universe.Lookup(t.Kind().String()); obj != nil {
		return obj.Type()
	}
	panic("unsupported library type " + t.String())
}

func (m importedNames) signature(t reflect.Type, recv *types.Var) *types.Signature {
	tuple := func(start, n int, at func(int) reflect.Type) *types.Tuple {
		params := make([]*types.Var, 0, n-start)
		for i := start; i < n; i++ {
			params = append(params, types.NewVar(0, nil, "", m.lookup(at(i))))
		}
		return types.NewTuple(params...)
	}
	first := 0
	if recv != nil {
		first = 1
	}
	return types.NewSignatureType(recv, nil, nil, tuple(first, t.NumIn(), t.In), tuple(0, t.NumOut(), t.Out), t.IsVariadic())
}

func (m importedNames) method(name string, expr any) *types.Func {
	t := reflect.TypeOf(expr)
	recv := m.named[t.In(0)]
	sig := m.signature(t, types.NewVar(0, nil, "", recv))
	return types.NewFunc(0, recv.Obj().Pkg(), name, sig)
}

// Register the named type and its field layout without granting access to
// host values, constructors, methods or other package declarations.
func declaredType[T any]() libraryType {
	m := newImportedNames()
	t := m.lookup(reflect.TypeFor[T]())
	m.complete()
	return libraryType{t}
}
