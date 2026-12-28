package main

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"golang.org/x/mod/module"
)

const (
	modulePath  = "github.com/joeykchen/ixgo2"
	runtimePath = modulePath + "/runtime"
	xgoPath     = modulePath + "/xgo"
)

type scalarMapping struct {
	pkg   *types.Package
	name  string
	basic *types.Basic
}

type valueObject struct {
	pkg        *types.Package
	name       string
	scriptType string
	resolve    string
	packer     string // optional host helper for unboxed payloads
}

type recordEntry struct {
	pkg  *types.Package
	name string
}

// Imported names are local to one generated file. The receiver and factory
// names reserved by the host are shared across all files.
type bindingFile struct {
	reserved    map[string]bool
	imports     map[string]*types.Package
	initImports []string
	wrappers    strings.Builder
}

func (g *bindingFile) importInit(path string) {
	if !slices.Contains(g.initImports, path) {
		g.initImports = append(g.initImports, path)
	}
}

type generator struct {
	extension *extensionPlan
	skipped   *skipReport
	bindingFile
	frontend *bindingFile // shares the binding file unless -runtime splits the packages
	builtinIndex
	cacheBindings       bool
	factory             string // optional project constructor in the host package
	seen                map[string]bool
	stubs               map[string]*scriptPackage
	scalars             map[types.Type]scalarMapping
	values              map[types.Type]valueObject
	records             map[types.Type]recordEntry
	packages            map[string]*types.Package // bound packages by import path
	handle, enum, proxy bool
	callbacks           map[string]string
	callOnce            map[string]bool
	calls               strings.Builder
	shared              strings.Builder
	image               image.Requirements
	provider            string
	contracts           map[string]bindingContract
	factoryUses         map[string]int
	factories           map[string]string
	omit                []string
}

func newGenerator() *generator {
	g := &generator{
		factoryUses:  make(map[string]int),
		factories:    make(map[string]string),
		seen:         make(map[string]bool),
		builtinIndex: make(builtinIndex),
		bindingFile: bindingFile{
			reserved: make(map[string]bool),
			imports:  map[string]*types.Package{"ixgo2": types.NewPackage(runtimePath, "runtime")},
		},
	}
	g.frontend = &g.bindingFile
	return g
}

func (g *generator) splitRuntime(path string) {
	g.frontend = &bindingFile{
		reserved: g.reserved,
		imports: map[string]*types.Package{
			"ixgo2":        g.imports["ixgo2"],
			"ixgenRuntime": types.NewPackage(path, "runtime"),
		},
	}
}

func (g *generator) split() bool { return g.frontend != &g.bindingFile }

// Build shared closures only once. Cached hosts already do that for the
// entire table, so they need no second map at package initialization.
func (g *generator) sharedCalls() *strings.Builder {
	if g.cacheBindings {
		return &g.calls
	}
	return &g.shared
}

type builtinIndex map[string][]string

func (b builtinIndex) isBuiltin(pkg *types.Package, name string) bool {
	names, ok := b[pkg.Path()]
	if !ok {
		names = compiler.BuiltinNames(pkg.Path())
		b[pkg.Path()] = names
	}
	_, found := slices.BinarySearch(names, name)
	return found
}

func (g *generator) generateBindings(m manifest, index *loader.Index, root fs.FS) ([]byte, error) {
	g.skipped = m.skipped
	g.callOnce = m.callOnce
	g.extension = m.extension
	if m.archive != "" {
		g.provider = "host"
	} else if m.extension != nil {
		g.provider = "extension:" + m.Bindings[0].Path
	}
	if g.provider != "" {
		g.contracts = make(map[string]bindingContract)
	}
	if m.needsBase(g.image.Hosts) {
		if err := module.CheckImportPath(m.Base); err != nil {
			return nil, fmt.Errorf("base bindings: %w", err)
		}
		g.imports["ixgenBase"] = types.NewPackage(m.Base, "")
		g.omit = m.omit
	}
	if m.BuildTag != "" && !validPackageName(m.BuildTag) {
		return nil, fmt.Errorf("invalid build_tag %q", m.BuildTag)
	}
	// Local adapter variables and custom base factories can change between calls.
	g.cacheBindings = g.split() && m.archive != "" && (m.Base == "" || m.Base == xgoLibrary) &&
		!slices.ContainsFunc(m.Bindings, func(b packageBindings) bool { return len(b.Adapters) != 0 })
	if err := g.bind(m, index, root); err != nil {
		return nil, err
	}
	if err := m.classes.emitExits(g); err != nil {
		return nil, err
	}
	g.emitFactory(m.classes)
	return g.source(m.Package, m.BuildTag)
}

// Receiver grants are package-wide. Conversions stay local to their group.
func (g *generator) bind(m manifest, index *loader.Index, root fs.FS) error {
	// Resolve names across all groups before assigning the first import alias.
	for _, group := range m.Bindings {
		if err := g.reserveResolvers(group); err != nil {
			return err
		}
	}
	if m.archive != "" {
		if err := g.embedHost(m.archive, m.Lifecycle, index.Build, m.classes); err != nil {
			return err
		}
	}
	for _, rule := range m.instances {
		if err := g.emitInstance(index, rule); err != nil {
			return fmt.Errorf("//ixgo:instance %s.%s: %w", rule.path, rule.name, err)
		}
	}
	g.packages = make(map[string]*types.Package)
	groups := make([]*groupEmitter, len(m.Bindings))
	for i, group := range m.Bindings {
		pkg, seen := g.packages[group.Path]
		if !seen {
			var err error
			pkg, err = index.Import(group.Path)
			if err != nil {
				return err
			}
			if m.Lifecycle != nil {
				for _, base := range m.projects[group.Path] {
					if err := g.emitLifecycleEntry(pkg, base, m.Lifecycle); err != nil {
						return err
					}
				}
			}
			g.packages[group.Path] = pkg
		}
		if err := g.addSources(pkg, group, root, index); err != nil {
			return err
		}
		o := &groupEmitter{g: g, pkg: pkg, group: group, used: make(map[string]bool)}
		groups[i] = o
		if plan := m.plans[group.Path]; plan != nil {
			o.extraPackage = plan.extra && !seen
			if plan.unwrapPkg != nil && (o.extraPackage || group.Unwrap == "") {
				o.unwrapPkg, o.group.Unwrap = plan.unwrapPkg, plan.unwrap
			}
		}
		if m.extension != nil {
			if err := o.emitExtension(); err != nil {
				return err
			}
		}
		if err := g.emitAdapters(group, root, m.Package); err != nil {
			return err
		}
		if !seen && m.classes != nil && group.Path == m.classes.path {
			o.classes = m.classes
			if err := m.classes.bind(g, pkg); err != nil {
				return err
			}
		}
		if err := o.prepareReceivers(); err != nil {
			return err
		}
	}
	if m.Lifecycle != nil {
		for _, path := range slices.Sorted(maps.Keys(m.projects)) {
			if len(m.projects[path]) > 0 && g.packages[path] == nil {
				return fmt.Errorf("lifecycle requires bindings for %s", path)
			}
		}
	}
	// Finish each pass across all packages before the next one. In
	// particular, explicit types take precedence over discovered aliases,
	// and return types must be known before emitting calls.
	run := func(passes ...func(*groupEmitter) error) error {
		for _, pass := range passes {
			for _, group := range groups {
				if err := pass(group); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := run(
		(*groupEmitter).emitScalars,
		(*groupEmitter).emitAutoScalars,
		(*groupEmitter).prepareSelection,
		(*groupEmitter).emitRecords,
		(*groupEmitter).emitAutoRecords,
		(*groupEmitter).emitAliases,
	); err != nil {
		return err
	}
	filterMethods(groups...)
	return run(
		(*groupEmitter).emitGroup,
		(*groupEmitter).emitHandles,
		(*groupEmitter).registerExtension,
	)
}

// Package aliases must not shadow resolvers in the generated file.
func (g *generator) reserveResolvers(group packageBindings) error {
	for _, typ := range slices.Sorted(maps.Keys(group.CallbackInputs)) {
		name := group.CallbackInputs[typ]
		if !validCallbackResolver(name) {
			return fmt.Errorf("%s: invalid callback input resolver %q", group.Path, name)
		}
		g.reserved[name] = true
	}
	for _, typ := range slices.Sorted(maps.Keys(group.Objects)) {
		if name := group.Objects[typ].Resolve; name != "" {
			if !validResolver(name) {
				return fmt.Errorf("%s: invalid resolver %q", group.Path, name)
			}
			g.reserved[name] = true
		}
	}
	return nil
}

func validResolver(name string) bool {
	return validPackageName(name) && !reservedName(name) && name != "init" && name != "ixgo2"
}

func (o *groupEmitter) preparePackageFilters() error {
	group := o.group
	o.explicitNames = explicitNames(group.Names)
	o.explicitLits = explicitNames(group.Literals)
	if !group.Auto && !hasWildcard(group.Names) && !hasWildcard(group.Literals) {
		if group.SkipUnsupported {
			return fmt.Errorf("%s: skip_unsupported requires auto or a wildcard pattern", o.pkg.Path())
		}
		if len(group.Exclude) != 0 {
			return fmt.Errorf("%s: exclude requires auto or a wildcard pattern", o.pkg.Path())
		}
	}
	if !group.Auto || len(group.Exclude) == 0 {
		return nil
	}
	explicitTypes := make(map[string]bool, len(group.Records)+len(group.Aliases))
	for _, entry := range group.Records {
		explicitTypes[strings.TrimPrefix(entry, "*")] = true
	}
	for _, name := range group.Aliases {
		explicitTypes[name] = true
	}
	return o.excludeSymbols(packageNames[types.Object](o.pkg), func(name string) bool {
		obj := o.pkg.Scope().Lookup(name)
		_, scalar := group.Scalars[name]
		return obj != nil && obj.Exported() && !scalar && !explicitTypes[name]
	})
}

// Auto selection can exclude any unclaimed export. Wildcards can only
// exclude names they selected. Explicit grants take precedence in both.
func (o *groupEmitter) excludeSymbols(exports func() []string, eligible func(string) bool) error {
	excluded, err := expand(o.group.Exclude, exports)
	if err != nil {
		return fmt.Errorf("%s: exclude: %w", o.pkg.Path(), err)
	}
	o.excluded = make(map[string]bool, len(excluded))
	for _, name := range excluded {
		if o.explicitNames[name] || o.explicitLits[name] || !eligible(name) {
			return fmt.Errorf("%s: invalid exclusion %s", o.pkg.Path(), name)
		}
		o.excluded[name] = true
	}
	return nil
}

// Explicit names always go through the normal diagnostics. Only wildcard
// or discovered exports can be dropped when their signature is unsupported.
func (o *groupEmitter) filterSymbols(names []string, explicit map[string]bool) []string {
	auto := o.group.Auto || o.group.SkipUnsupported
	if !auto && len(o.excluded) == 0 {
		return names
	}
	var selected []string
	for _, name := range names {
		if !explicit[name] {
			if auto {
				if !o.autoCandidate(name) {
					continue
				}
				obj := o.pkg.Scope().Lookup(name)
				if err := o.checkSymbol(obj); err != nil {
					o.g.skipped.report(o.pkg.Path(), "", obj, err)
					continue
				}
			} else if o.excluded[name] {
				continue
			}
		}
		selected = append(selected, name)
	}
	return selected
}

func (o *groupEmitter) prepareSelection() error {
	pkg, group := o.pkg, &o.group
	// Source methods still satisfy interfaces, but need neither record
	// discovery nor a generated adapter.
	if group.Auto && o.stub != nil && len(o.stub.sourceMethods) > 0 {
		for i := range o.receivers {
			r := &o.receivers[i]
			obj, external := group.Objects[r.name]
			if !external {
				continue
			}
			prefix := scriptType(obj, r.name) + "."
			r.methods = slices.DeleteFunc(r.methods, func(method string) bool {
				_, supplied := o.stub.sourceMethods[prefix+method]
				return supplied && !r.explicit[method] && obj.Symbols[method] == ""
			})
		}
	}
	resolve := func(names []string, all func() []string) ([]string, error) {
		if group.Auto && len(names) == 0 {
			return all(), nil
		}
		return expand(names, all)
	}
	var err error
	group.Names, err = resolve(group.Names, packageNames[*types.Func](pkg))
	if err != nil {
		return fmt.Errorf("%s: functions: %w", pkg.Path(), err)
	}
	group.Literals, err = resolve(group.Literals, packageNames[*types.Const](pkg))
	if err != nil {
		return fmt.Errorf("%s: literals: %w", pkg.Path(), err)
	}
	if !group.Auto && len(group.Exclude) != 0 {
		candidates := slices.Concat(group.Names, group.Literals)
		slices.Sort(candidates)
		candidates = slices.Compact(candidates)
		err := o.excludeSymbols(func() []string { return candidates }, func(name string) bool {
			_, found := slices.BinarySearch(candidates, name)
			return found
		})
		if err != nil {
			return err
		}
	}
	group.Literals = o.filterSymbols(group.Literals, o.explicitLits)
	return nil
}

func (o *groupEmitter) emitGroup() error {
	g, pkg, group := o.g, o.pkg, &o.group
	if err := o.emitMethods(); err != nil {
		return err
	}
	group.Names = o.filterSymbols(group.Names, o.explicitNames)
	// Earlier groups are already emitted. Count only this group's new uses
	// while retaining factories created by any earlier group.
	clear(g.factoryUses)
	for _, name := range group.Names {
		fn, ok := pkg.Scope().Lookup(name).(*types.Func)
		if !ok || group.Effects[name] != "" || slices.Contains(group.NativeArgs, name) {
			continue
		}
		if typ, err := plainSignature(fn.Signature(), false); err == nil {
			g.factoryUses[typ]++
		}
	}
	// All candidates in an extra host package may have been skipped.
	if !o.extraPackage && emptyGroup(*group) && o.records.Len() == 0 && !o.autoEmitted {
		return fmt.Errorf("%s: missing binding names", group.Path)
	}
	for _, name := range slices.Sorted(maps.Keys(group.Effects)) {
		if !slices.Contains(group.Names, name) {
			return fmt.Errorf("%s: intrinsic %q must be listed in names", group.Path, name)
		}
	}
	for _, name := range group.NativeArgs {
		fn, ok := pkg.Scope().Lookup(name).(*types.Func)
		if !ok || !slices.Contains(group.Names, name) || entryClass(fn) != "" || o.usesAdapted(fn.Signature()) {
			return fmt.Errorf("%s: native_args requires an ordinary function listed in names, got %q", group.Path, name)
		}
	}
	for _, name := range group.Literals {
		key := group.Path + "." + name
		if err := g.claim(key); err != nil {
			return err
		}
		c, ok := pkg.Scope().Lookup(name).(*types.Const)
		if !ok || !c.Exported() || g.isBuiltin(pkg, name) {
			return fmt.Errorf("%s: expected an exported non-builtin constant", key)
		}
		if err := g.emitConstant(c, true); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	for _, name := range group.Names {
		key := group.Path + "." + name
		if err := g.claim(key); err != nil {
			return err
		}
		obj := pkg.Scope().Lookup(name)
		if obj == nil || !obj.Exported() {
			return fmt.Errorf("unknown exported symbol %s", key)
		}
		if err := o.emitSymbol(obj); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return o.validate()
}

const (
	generatedHeader = "// Code generated by ixgo2gen. DO NOT EDIT.\n\n"
	runtimeHeader   = "// Code generated by ixgo2gen -runtime. DO NOT EDIT.\n\n"
)

func (g *bindingFile) header(header, packageName, buildTag string) *bytes.Buffer {
	var src bytes.Buffer
	src.WriteString(header)
	if buildTag != "" {
		fmt.Fprintf(&src, "//go:build %s\n\n", buildTag)
	}
	fmt.Fprintf(&src, "package %s\n\nimport (\n", packageName)
	for _, path := range g.initImports {
		fmt.Fprintf(&src, "_ %q\n", path)
	}
	for _, alias := range slices.Sorted(maps.Keys(g.imports)) {
		pkg := g.imports[alias]
		if alias != pkg.Name() {
			src.WriteString(alias + " ")
		}
		fmt.Fprintf(&src, "%q\n", pkg.Path())
	}
	src.WriteString(")\n\n")
	return &src
}

// The compiler starts from the same native adapters as the runtime and
// replaces each fingerprint with the declarations it must compile.
func (g *generator) frontendSource(m manifest) ([]byte, error) {
	src := g.frontend.header(generatedHeader, m.Package, m.BuildTag)
	src.WriteString(g.frontend.wrappers.String())
	return format.Source(src.Bytes())
}

func (g *generator) source(packageName, buildTag string) ([]byte, error) {
	var stringsPkg string
	if len(g.omit) > 0 {
		stringsPkg = g.importAlias(types.NewPackage("strings", "strings"))
	}
	hasBase := g.imports["ixgenBase"] != nil
	header := generatedHeader
	if g.split() {
		// The host imports its runtime child. Check actual imports, since
		// type-only grants need no reference to their original Go package.
		dst := g.frontend.imports["ixgenRuntime"].Path()
		host := strings.TrimSuffix(dst, "/runtime")
		for _, pkg := range g.imports {
			if pkg.Path() == dst || pkg.Path() == host {
				return nil, fmt.Errorf("-runtime: import cycle: %s cannot import %s", dst, pkg.Path())
			}
		}
		header, packageName = runtimeHeader, "runtime"
	}
	src := g.header(header, packageName, buildTag)
	if g.cacheBindings {
		src.WriteString("func ixgenBuildBindings() ixgo2.Bindings {")
	} else {
		src.WriteString("// Bindings returns a fresh set of explicitly selected host bindings.\nfunc Bindings() ixgo2.Bindings {")
	}
	hasShared := g.shared.Len() > 0
	useTable := hasBase || hasShared || g.cacheBindings
	if useTable {
		src.WriteString("ixgenTable := ")
	} else {
		src.WriteString("return ")
	}
	src.WriteString("ixgo2.Bindings{\n")
	if err := g.writeSourcePackages(src); err != nil {
		return nil, err
	}
	fmt.Fprintf(src, "%s}\n", g.calls.String())
	if hasShared {
		src.WriteString("for key, value := range ixgenStatic { ixgenTable[key] = value }\n")
	}
	if hasBase {
		src.WriteString("for key, value := range ixgenBase.Bindings() {\n")
		for _, path := range g.omit {
			fmt.Fprintf(src, "if %s.HasPrefix(key, %q) { continue }\n", stringsPkg, path+".")
		}
		src.WriteString("if _, exists := ixgenTable[key]; !exists { ixgenTable[key] = value }\n}\n")
	}
	if useTable {
		src.WriteString("return ixgenTable\n")
	}
	src.WriteString("}\n")
	if hasShared {
		fmt.Fprintf(src, "\nvar ixgenStatic = ixgo2.Bindings{\n%s}\n", g.shared.String())
	}
	if g.proxy {
		src.WriteString(proxyReceiver)
	}
	if g.handle {
		src.WriteString(handleValue)
	}
	if g.enum {
		src.WriteString(enumValue)
	}
	src.WriteString(g.wrappers.String())
	if g.contracts != nil || g.image.Hosts != nil {
		return g.finishBindings(src)
	}
	return format.Source(src.Bytes())
}

func (g *generator) claim(key string) error {
	if g.seen[key] {
		return fmt.Errorf("duplicate binding %q", key)
	}
	g.seen[key] = true
	return nil
}

// Check native and script names before reserving a generated symbol.
func (g *generator) claimGenerated(pkg *types.Package, name string) (string, error) {
	stub := g.stubs[pkg.Path()]
	if pkg.Scope().Lookup(name) != nil || stub != nil && stub.decls[name] != token.ILLEGAL {
		return "", fmt.Errorf("generated symbol %s already exists", name)
	}
	key := pkg.Path() + "." + name
	return key, g.claim(key)
}

// Keep generated helpers distinct from host names and package aliases.
const helperPrefix = "ixgen"

func reservedName(name string) bool {
	switch name {
	case "f", "c", "Bindings", "BindingContract", "BindingContracts", "ExtensionSpec", "NewHost", "NewReleaseHost", "EntryPoints", "MarshalBytecode":
		return true
	}
	return types.Universe.Lookup(name) != nil || strings.HasPrefix(name, helperPrefix)
}

func (g *bindingFile) importAlias(pkg *types.Package) string {
	base := pkg.Name()
	if strings.HasPrefix(base, helperPrefix) {
		base = "_" + base
	}
	alias := base
	for i := 1; ; i++ {
		reserved := reservedName(alias) || g.reserved[alias]
		if prev := g.imports[alias]; !reserved && (prev == nil || prev.Path() == pkg.Path()) {
			break
		}
		alias = fmt.Sprintf("%s%d", base, i)
	}
	g.imports[alias] = pkg
	return alias
}

// All groups for a path share one script package.
func (g *generator) sourcePackage(pkg *types.Package) (*scriptPackage, error) {
	if pkg.Name() == "main" || compiler.IsReservedPackage(pkg.Path()) {
		return nil, fmt.Errorf("%s: cannot generate a source package for a command or reserved package", pkg.Path())
	}
	if g.stubs == nil {
		g.stubs = make(map[string]*scriptPackage)
	}
	stub := g.stubs[pkg.Path()]
	if stub == nil {
		stub = &scriptPackage{
			pkgName: pkg.Name(),
			decls:   make(map[string]token.Token),
			wrapped: make(map[string]bool),
			direct:  make(map[string]map[string]bool),
		}
		g.stubs[pkg.Path()] = stub
	}
	return stub, nil
}
