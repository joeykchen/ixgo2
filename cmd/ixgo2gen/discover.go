package main

import (
	"fmt"
	"go/token"
	"go/types"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"golang.org/x/mod/module"
)

func frameworkClasses(mod *modfile.File, includeWork bool) (map[string][]string, error) {
	gox := mod.Syntax.Name
	if len(mod.Projects) == 0 {
		return nil, fmt.Errorf("expected at least one project in %s", gox)
	}
	classes := make(map[string][]string)
	for _, p := range mod.Projects {
		if len(p.PkgPaths) == 0 {
			return nil, fmt.Errorf("%s: missing package for %s", gox, p.Class)
		}
		// All listed packages provide type information. Only the first
		// declares the project and work classes.
		for _, path := range p.PkgPaths {
			if _, ok := classes[path]; !ok {
				classes[path] = nil
			}
		}
		path := p.PkgPaths[0]
		if p.Class != "" {
			classes[path] = append(classes[path], p.Class)
		}
		if !includeWork {
			if p.Class == "" {
				return nil, fmt.Errorf("%s: lifecycle requires a project base", gox)
			}
			continue
		}
		for _, cl := range p.Works {
			if cl.Class != "" {
				classes[path] = append(classes[path], cl.Class)
			}
		}
	}
	for path, names := range classes {
		slices.Sort(names)
		classes[path] = slices.Compact(names)
	}
	return classes, nil
}

func validHostPath(path string) bool {
	return module.CheckImportPath(path) == nil && !strings.Contains(path, "...")
}

// Additional host arguments name either a package of native commands or
// individual Go files to interpret. Keep sibling files private in the latter case.
func (m *manifest) addHostPackages(exports exportFiles, root string, args []string) error {
	for _, arg := range args {
		p, file := arg, ""
		if path.Ext(arg) == ".go" {
			p, file = path.Dir(arg), path.Base(arg)
		}
		if p == "." || p == ".." || strings.HasPrefix(arg, "./") || strings.HasPrefix(arg, "../") {
			var err error
			p, err = exports.packagePath(filepath.Join(root, filepath.FromSlash(p)))
			if err != nil {
				return err
			}
		}
		if !validHostPath(p) {
			return fmt.Errorf("invalid host package %q", arg)
		}
		idx := slices.IndexFunc(m.Bindings, func(b packageBindings) bool { return b.Path == p })
		if idx < 0 {
			idx = len(m.Bindings)
			m.Bindings = append(m.Bindings, packageBindings{Path: p})
		}
		g := &m.Bindings[idx]
		if file == "" {
			g.Auto, g.UnwrapAny = true, true
			m.packagePlan(p).extra = true
		} else {
			g.SourceFiles = append(g.SourceFiles, file)
		}
	}
	return nil
}

// Read framework declarations and explicitly selected packages for this target.
func (m *manifest) frameworkHints(exports exportFiles, classes map[string][]string, roots []string, overrides hostSelection, genDir string) error {
	if overrides.Path != "" && !slices.Contains(roots, overrides.Path) {
		return fmt.Errorf("%s: -hints requires an automatically selected framework package", overrides.Path)
	}
	if len(overrides.exits) != 0 {
		if m.classes == nil || m.classes.path != overrides.Path {
			return fmt.Errorf("//ixgo:scoped-exit requires dynamic project and work classes")
		}
		m.classes.exits = overrides.exits
	}
	// Resolve every explicit selection and exclusion before checking calls
	// between packages. Selection order must not change the available API.
	groups := make([]packageBindings, len(roots))
	for i, path := range roots {
		groups[i].Path = path
		if path == overrides.Path {
			groups[i] = overrides.packageBindings
		}
	}
	all := append(groups, m.Bindings...)
	// Without a module path, only discover commands that need no implicit
	// internal imports from the generated Go package.
	output, _ := exports.packagePath(genDir)
	discovery := sourceDiscovery{manifest: m, exports: exports, output: output, automatic: make(map[string]*packageBindings)}
	for i := range all {
		g := &all[i]
		if i >= len(roots) && len(classes[g.Path]) > 0 {
			return fmt.Errorf("%s is already a framework package", g.Path)
		}
		files := exports.GoFiles[g.Path]
		for _, name := range g.SourceFiles {
			if !slices.Contains(files, name) {
				return fmt.Errorf("%s: %s is not a Go file for this target", g.Path, name)
			}
		}
		if i < len(roots) || g.Auto {
			discovery.automatic[g.Path] = g
		} else {
			files = g.SourceFiles
		}
		if err := readHints(g, exports, files); err != nil {
			return err
		}
	}
	for i := range all {
		g := &all[i]
		if discovery.automatic[g.Path] != nil {
			if err := discovery.inferSources(g, overrides); err != nil {
				return err
			}
		}
	}
	m.Bindings = slices.DeleteFunc(all, func(g packageBindings) bool {
		return !g.Auto && emptyGroup(g) && len(g.Exclude) == 0
	})
	return nil
}

// Discover static functions and constants without rendering throwaway
// adapters. Receiver discovery also checks the requested conversion rules.
func (m *manifest) discoverPackages(index *loader.Index, paths []string, classes map[string][]string, objects bool, diagnostics io.Writer) error {
	for _, path := range paths {
		// Native launchers already supply the class package. Keep discovering
		// the other packages listed on the same gox.mod project line.
		if m.classes != nil && m.classes.path == path {
			continue
		}
		pkg, err := index.Import(path)
		if err != nil {
			return err
		}
		probe := newGenerator()
		g := packageBindings{Path: path}
		receivers := classes[path]
		// A hint on a package function must not change how the framework
		// initializes a zero-value class. Keep using its normal proxy.
		idx := slices.IndexFunc(m.Bindings, func(b packageBindings) bool { return b.Path == path })
		if idx >= 0 {
			g = m.Bindings[idx]
			for _, name := range receivers {
				if _, ok := g.Objects[name]; ok {
					return fmt.Errorf("%s.%s: object directives require a native class launcher", path, name)
				}
			}
			if err := probe.addSources(pkg, g, nil, index); err != nil {
				return err
			}
		}
		names := pkg.Scope().Names()
		// Without a project declaration the caller supplied the package
		// explicitly. Offer its exported object types for review.
		if objects && classes == nil {
			for _, name := range names {
				typ, ok := pkg.Scope().Lookup(name).(*types.TypeName)
				if !ok || !typ.Exported() {
					continue
				}
				_, iface := typ.Type().Underlying().(*types.Interface)
				_, record := typ.Type().Underlying().(*types.Struct)
				if iface || record && !typ.IsAlias() {
					receivers = append(receivers, name)
				}
			}
		}
		hasClasses := len(receivers) > 0
		stub := probe.stubs[path]
		for _, name := range names {
			if !token.IsExported(name) || hasClasses && name == "XGoPackage" ||
				slices.Contains(g.Exclude, name) || stub != nil && stub.decls[name] != token.ILLEGAL {
				continue
			}
			obj := pkg.Scope().Lookup(name)
			if hasClasses && strings.HasPrefix(name, "XGot_") {
				if class := entryClass(obj); class != "" && slices.Contains(receivers, class) {
					g.Names = append(g.Names, name)
				}
				continue
			}
			_, fn := obj.(*types.Func)
			_, constant := obj.(*types.Const)
			if !fn && !(constant && hasClasses) {
				continue
			}
			if probe.isBuiltin(pkg, name) {
				fmt.Fprintf(diagnostics, "skip %s.%s: already provided by ixgo2\n", path, name)
				continue
			}
			if _, err := selectSymbol(&g, obj, objects && constant); err != nil {
				fmt.Fprintf(diagnostics, "skip %s.%s: %v\n", path, name, err)
			}
		}
		if hasClasses {
			probe.discoverMethods(pkg, receivers, &g, objects, diagnostics)
		}
		g.Exclude = nil // exact exclusions were applied during discovery
		if idx >= 0 {
			m.Bindings = slices.Delete(m.Bindings, idx, idx+1)
		}
		if !emptyGroup(g) {
			m.Bindings = append(m.Bindings, g)
		} else {
			m.Imports = append(m.Imports, path)
		}
	}
	if len(m.Bindings) == 0 {
		return fmt.Errorf("no compatible exported functions, constants or methods")
	}
	return nil
}

func (g *generator) discoverMethods(pkg *types.Package, classes []string, group *packageBindings, objects bool, diagnostics io.Writer) {
	stub, err := g.sourcePackage(pkg)
	if err != nil {
		fmt.Fprintln(diagnostics, "skip", err)
		return
	}
	group.ProxyTypes = make(map[string][]string)
	if objects {
		group.Objects = make(map[string]objectBinding)
	}
	emitter := groupEmitter{g: g, pkg: pkg, stub: stub, group: *group}
	for _, name := range classes {
		methods, err := emitter.receiverMethods(name, objects)
		if err != nil {
			fmt.Fprintln(diagnostics, "skip", err)
			continue
		}
		var selected []string
		for sel, fn := range exportedMethods(methods) {
			method := fn.Name()
			if err := emitter.emit(name, method, sel, objects, false); err != nil {
				fmt.Fprintln(diagnostics, "skip", err)
				continue
			}
			selected = append(selected, method)
		}
		if len(selected) == 0 {
			continue
		}
		if objects {
			group.Objects[name] = objectBinding{Methods: selected}
		} else {
			group.ProxyTypes[name] = selected
		}
	}
}
