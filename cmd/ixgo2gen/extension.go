package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// An extension adds a small public declaration set and bridges for its
// zero-value receivers and generic callbacks. All other grants belong to
// the same packageBindings plan as host discovery and -require.
type extensionPlan struct {
	positions    *token.FileSet
	files        map[string]loader.File
	entries      []*ast.FuncDecl
	callbacks    []extensionCallback
	declarations []string
}

// Explicit files replace discovery. Only dedicated adapter and script
// locations are eligible, even if the host exports additional functions.
func (p *extensionPlan) selectFiles(group *packageBindings, root fs.FS, build *sourcefs.Context, args []string, split bool) ([]string, error) {
	var candidates, names []string
	for _, arg := range args {
		if strings.HasSuffix(arg, ".go") {
			candidates = append(candidates, arg)
		} else {
			names = append(names, arg)
		}
	}
	if len(candidates) != 0 {
		build = nil // Explicit inputs bypass target selection.
	} else {
		scripts, err := fs.Glob(root, "_script/*.go")
		if err != nil {
			return nil, err
		}
		candidates = append(scripts, "adapters.go")
	}
	for _, file := range candidates {
		script := strings.HasPrefix(file, "_script/")
		if !script {
			var err error
			file, err = adapterPath(group.Path, file, split)
			if err != nil {
				return nil, err
			}
		}
		if _, ok := p.files[file]; ok {
			return nil, fmt.Errorf("%s: duplicate extension file %q", group.Path, file)
		}
		src, err := loader.Read(p.positions, root, file, build)
		if build != nil && !script && errors.Is(err, fs.ErrNotExist) {
			continue // Only the default adapters.go is optional.
		}
		if err != nil {
			return nil, err
		}
		if src.Tree == nil {
			continue
		}
		p.files[file] = src
		if script {
			group.Sources = append(group.Sources, file)
		} else {
			group.Adapters = append(group.Adapters, file)
		}
	}
	return names, nil
}

// Load the selected scripts once. Selection grants no symbols to an emitter
// until all explicit requests have passed validation.
func (m *manifest) planExtension(exports exportFiles, path string, root fs.FS, args []string, split bool) error {
	pkg, err := exports.Import(path)
	if err != nil {
		return err
	}
	group := packageBindings{
		Path:    path,
		Objects: make(map[string]objectBinding),
	}
	p := &extensionPlan{positions: exports.Positions, files: make(map[string]loader.File)}
	names, err := p.selectFiles(&group, root, &exports.Build, args, split)
	if err != nil {
		return err
	}
	declared := make(map[string]bool)
	for _, file := range group.Sources {
		for _, decl := range p.files[file].Tree.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() || fn.Body == nil {
				continue
			}
			if fn.Recv == nil {
				declared[fn.Name.Name] = true
			}
			p.entries = append(p.entries, fn)
		}
	}
	hints := packageBindings{Path: path}
	if err := readHints(&hints, exports, exports.GoFiles[path]); err != nil {
		return err
	}
	for _, name := range hints.Exclude {
		declared[name] = true
	}
	auto := len(names) == 0
	if auto {
		names = pkg.Scope().Names()
	} else {
		for _, name := range []string{"GopPackage", "XGoPackage"} {
			if _, ok := pkg.Scope().Lookup(name).(*types.Const); ok && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	p.callbacks = extensionCallbacks(pkg, exports, names, declared)
	for _, cb := range p.callbacks {
		declared[cb.name] = true // The callback bridge supplies this generic function.
	}
	builtins := make(builtinIndex)
	for _, name := range names {
		if auto && (!token.IsExported(name) || declared[name] || builtins.isBuiltin(pkg, name)) {
			continue
		}
		obj := pkg.Scope().Lookup(name)
		if obj == nil || !obj.Exported() {
			return fmt.Errorf("%s: unknown export %q", path, name)
		}
		if err := p.selectExport(&group, obj, auto, m.skipped); err != nil {
			return err
		}
	}
	m.extension = p
	m.Bindings = []packageBindings{group}
	return nil
}

func (p *extensionPlan) selectExport(group *packageBindings, obj types.Object, auto bool, skipped *skipReport) error {
	name := obj.Name()
	if o, ok := obj.(*types.TypeName); ok {
		typ, ok := o.Type().(*types.Named)
		if !ok || nonGenericStruct(typ) == nil {
			if auto {
				return nil
			}
			return fmt.Errorf("%s: expected a non-generic named struct", name)
		}
		binding := objectBinding{Storage: &objectStorage{Init: "XgoNew" + name}}
		if hasExportedMethod(types.NewMethodSet(types.NewPointer(typ))) {
			binding.Methods, binding.SkipUnsupported = []string{"*"}, true
		} else if auto && !slices.ContainsFunc(p.callbacks, func(c extensionCallback) bool { return c.recv == name }) {
			return nil
		}
		group.Objects[name] = binding
		p.declarations = append(p.declarations, "type "+name+" struct{ native any }")
		return nil
	}
	decl, err := selectSymbol(group, obj, obj.Type() == types.Typ[types.UntypedFloat])
	if err != nil {
		if auto {
			skipped.report(group.Path, "", obj, err)
			return nil
		}
		return fmt.Errorf("%s.%s: %w", group.Path, name, err)
	}
	p.declarations = append(p.declarations, decl)
	return nil
}

// Script-side declarations omit the implementation and its private imports.
// The binder has already indexed the sources, including reserved bridge names.
func (e *groupEmitter) emitExtension() error {
	if _, err := e.ensureStub(); err != nil {
		return err
	}
	p, g, pkg := e.g.extension, e.g, e.pkg
	e.api = new(strings.Builder)
	fmt.Fprintf(e.api, "package %s\n\n", pkg.Name())
	for _, fn := range p.entries {
		sig := *fn
		sig.Body = nil
		if err := format.Node(e.api, p.positions, &sig); err != nil {
			return err
		}
		if fn.Type.TypeParams != nil {
			// Generic functions must have a body even in type declarations.
			e.api.WriteString(" {}")
		}
		e.api.WriteByte('\n')
	}
	if len(p.callbacks) != 0 {
		g.imports["reflect"] = types.NewPackage("reflect", "reflect")
		g.imports["reflectx"] = types.NewPackage("github.com/goplus/reflectx", "reflectx")
		for _, cb := range p.callbacks {
			if err := e.emitExtensionCallback(cb); err != nil {
				return err
			}
		}
		g.wrappers.WriteString(structSampleHelper)
	}
	for _, name := range slices.Sorted(maps.Keys(e.group.Objects)) {
		key, err := g.claimGenerated(pkg, e.group.Objects[name].Storage.Init)
		if err != nil {
			return err
		}
		fmt.Fprintf(&g.calls, "%q: ixgo2.HostFunc[func() any](func(f ixgo2.CallFrame){ f.SetAny(0, new(%s.%s)) }),\n", key, g.importAlias(pkg), name)
	}
	for _, decl := range p.declarations {
		fmt.Fprintln(e.api, decl)
	}
	return nil
}

// Include only methods that survived the normal binding passes.
func (e *groupEmitter) registerExtension() error {
	if e.api == nil {
		return nil
	}
	g, stub, api, path := e.g, e.stub, e.api, e.group.Path
	for _, key := range slices.Sorted(maps.Keys(stub.methods)) {
		recv, _, _ := strings.Cut(key, ".")
		fmt.Fprintf(api, "func (*%s) %s\n", recv, stub.methods[key].signature)
	}
	if _, _, err := typecheck.Declarations(token.NewFileSet(), path, api.String()); err != nil {
		return err
	}
	_, src, err := sourceLiteral([]byte(api.String()), true)
	if err != nil {
		return err
	}
	fmt.Fprintf(&g.wrappers, `
// PackagePath is the script import path of this extension.
const PackagePath = %q
`, path)
	if g.split() {
		g.frontend.wrappers.WriteString(`
// PackagePath is the script import path of this extension.
const PackagePath = ixgenRuntime.PackagePath
`)
		maps := g.importAlias(types.NewPackage("maps", "maps"))
		fmt.Fprintf(&g.wrappers, `
// RegisterBindings adds this extension to a non-nil runtime binding map.
func RegisterBindings(dst ixgo2.Bindings) {
	%s.Copy(dst, Bindings())
}
`, maps)
	}
	file := g.frontend
	host := file.importAlias(types.NewPackage(xgoPath, "xgo"))
	fmt.Fprintf(&file.wrappers, `
const ixgenDeclarations = %s

// ExtensionSpec returns the generated declarations and bindings as one
// checked registration unit.
func ExtensionSpec() %s.ExtensionSpec {
	return %s.ExtensionSpec{PackagePath: PackagePath, Declarations: ixgenDeclarations, Bindings: Bindings}
}

// Register installs the public declarations and interpreter bindings.
func Register(h *%s.Host) {
	h.AddPackage(PackagePath, ixgenDeclarations, Bindings())
}

// RegisterChecked rejects package and binding conflicts without changing h.
func RegisterChecked(h *%[2]s.Host) error {
	return h.RegisterExtensions(ExtensionSpec())
}
`, src, host, host, host)
	if g.split() {
		fmt.Fprintf(&file.wrappers, `
// %[1]s pairs this extension's compiler and publication settings.
func %[1]s() %[2]s.ProjectExtension {
	return %[2]s.ProjectExtension{Source: ExtensionSpec(), Runtime: ixgenRuntime.ExtensionSpec()}
}
`, g.hostHelper("Extension"), host)
		g.wrappers.WriteString(`
// ExtensionSpec returns the runtime bindings and contracts as one unit.
func ExtensionSpec() ixgo2.ExtensionSpec {
	return ixgo2.ExtensionSpec{PackagePath: PackagePath, Bindings: Bindings, Contracts: BindingContracts}
}
`)
	}
	return nil
}
