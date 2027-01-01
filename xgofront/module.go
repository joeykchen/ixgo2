package xgofront

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"

	"github.com/joeykchen/ixgo2/internal/gofront"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// Dependency is a checked source package. Files and Patch are snapshots.
// Dir is the original filesystem for go:embed, nil for preselected files.
type Dependency struct {
	Files map[string]string
	Patch map[string]string
	Dir   fs.FS
}

// ParseModule loads an XGo entry package and its local dependencies from
// SourceDirs and the module declared in root's go.mod. Imported packages
// can mix Go and XGo files. Other imports use the importer and export data.
func (c Config) ParseModule(root fs.FS) (out *Package, err error) {
	defer recoverFrontend(&out, &err)
	return c.parseRoot(root, true)
}

// ASTFS lowers a directory with or without go.mod. Only the absence of
// go.mod selects a single package. Errors in local imports still propagate.
func (c Config) ASTFS(root fs.FS) (out *Source, err error) {
	defer recoverFrontend(&out, &err)
	return sourceAST(c.parseRoot(root, false))
}

func (c Config) parseRoot(root fs.FS, requireModule bool) (*Package, error) {
	if root == nil {
		return nil, fs.ErrInvalid
	}
	mod, err := sourcefs.ReadModule(root, c.UseModuleVersion)
	if err != nil && (requireModule || !errors.Is(err, fs.ErrNotExist)) {
		return nil, fmt.Errorf("XGo: %w", err)
	}
	return c.parseFS(root, mod, nil)
}

func (b *compilation) lowerEntry(files map[string][]byte) (*Package, error) {
	sources, trees, err := b.parseGoFiles("", files, nil)
	if err != nil {
		return nil, err
	}
	if b.track == nil {
		sources = nil
	}
	p, err := b.lower("", files, sources, trees...)
	if err == nil && sources != nil {
		p.src.Matches = b.track.sourceMatcher(b.context, sources)
	}
	return p, err
}

func (b *compilation) parseGoFiles(name string, files map[string][]byte, graph *exportGraph) (map[string]string, []*ast.File, error) {
	sources := make(map[string]string)
	for file, data := range files {
		if path.Ext(file) != ".go" {
			continue
		}
		if name == "" {
			ok, err := b.lookup.matches(&b.context, file, data)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
		}
		sources[file] = string(data)
	}
	if len(sources) != len(files) {
		graph = nil // Mixed packages hand the Go trees to XGo.
	}
	trees, err := graph.parseGo(b.fset, name, sources)
	return sources, trees, err
}

// A loader shares package identities across Go and XGo imports.
type loader struct {
	*compilation
	root          fs.FS
	overrides     map[string]fs.FS
	explicit      func(string) (files, patch map[string]string)
	declarations  map[string]string
	host, exports types.Importer
	classHooks    *classHooks
	cache         Packages
	graph         *exportGraph
}

func (m *loader) sourceDir(name string) (fs.FS, error) {
	if dir, ok := m.overrides[name]; ok {
		if dir == nil {
			return nil, fmt.Errorf("XGo import %q: %w", name, fs.ErrInvalid)
		}
		return dir, nil
	}
	return sourcefs.LocalDir(m.root, m.template.module.Path, name)
}

func (m *loader) Import(name string) (*types.Package, error) {
	if p, seen := m.cache[name]; seen {
		if p == nil {
			return nil, fmt.Errorf("import cycle through %q", name)
		}
		return p, nil
	}
	m.cache[name] = nil // Pending until the entire import chain succeeds.
	pkg, err := m.resolve(name)
	if err == nil && m.classHooks != nil && m.classHooks.path == name {
		pkg, err = m.classHooks.view(pkg)
	}
	if err != nil {
		delete(m.cache, name)
		return nil, err
	}
	if name == "runtime" {
		pkg = runtimeView(pkg, m.template.Target)
	}
	if _, source := m.template.Dependencies[name]; !source && m.template.constants != nil && m.template.Declarations[name] == nil {
		m.template.constants[name] = m.graph.snapshotConstants(name, pkg)
	}
	m.cache[name] = pkg
	return pkg, nil
}

func (m *loader) resolve(name string) (*types.Package, error) {
	var dep Dependency
	var hostErr, err error
	if m.explicit != nil {
		dep.Files, dep.Patch = m.explicit(name)
	}
	dep.Dir, err = m.sourceDir(name)
	_, declared := m.declarations[name]
	if dep.Dir == nil && err == nil || declared && dep.Files != nil {
		if m.host != nil {
			var pkg *types.Package
			pkg, hostErr = m.host.Import(name)
			if hostErr == nil && pkg != nil {
				return pkg, nil
			}
		}
		pkg, err := m.exports.Import(name)
		if declared && err == nil {
			m.template.Declarations[name] = pkg
		}
		if name == "runtime" && errors.Is(err, unavailable(name)) && !declared && dep.Files == nil {
			// The default archive only includes fmt and embed.
			return nil, nil
		}
		if err == nil {
			return pkg, nil
		}
		if dep.Files == nil || declared {
			return nil, errors.Join(hostErr, err)
		}
	}

	var pkg *types.Package
	if dep.Files != nil {
		dep.Files, dep.Dir = maps.Clone(dep.Files), nil
		pkg, err = m.checkGo(name, dep.Files, nil)
	} else if err == nil {
		pkg, dep.Files, err = m.load(name, dep.Dir)
	}
	if err == nil && dep.Patch != nil {
		dep.Patch = maps.Clone(dep.Patch)
		pkg, err = m.checkGo(name, dep.Patch, pkg)
	}
	if err != nil {
		return nil, fmt.Errorf("XGo import %q: %w", name, errors.Join(hostErr, err))
	}
	// Publish only a fully checked package. Failed imports can be retried.
	m.template.Dependencies[name] = dep
	return pkg, nil
}

// Bound function bodies can refer to native functions provided only by
// the backend. A patch may import its own path to access the base scope.
func (m *loader) checkGo(name string, files map[string]string, base *types.Package) (*types.Package, error) {
	dir := name
	if base != nil {
		dir += "@patch"
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no Go files in %q", dir)
	}
	trees, err := m.graph.parseGo(m.fset, dir, files)
	if err != nil {
		return nil, err
	}
	cfg := types.Config{Sizes: typecheck.Sizes, Importer: m, IgnoreFuncBodies: true, DisableUnusedImportCheck: true}
	if base == nil {
		return cfg.Check(name, m.fset, trees, nil)
	}
	cfg.Importer = importFunc(func(path string) (*types.Package, error) {
		if path == name {
			return base, nil
		}
		return m.Import(path)
	})
	pkg := gofront.Extend(base)
	return pkg, types.NewChecker(&cfg, m.fset, pkg, nil).Files(trees)
}

func (m *loader) load(name string, dir fs.FS) (*types.Package, map[string]string, error) {
	files, err := sourcefs.ReadPackage[[]byte](m.context, dir, m.lookup.accepts, false)
	if err != nil {
		return nil, nil, err
	}
	sources, trees, err := m.parseGoFiles(name, files, m.graph)
	if err != nil {
		return nil, nil, err
	}
	// A pre-generated package already includes the XGo declarations.
	if _, generated := sources["xgo_autogen.go"]; !generated && len(files) > len(sources) {
		p, err := m.lower(name, files, nil, trees...)
		if err != nil {
			return nil, nil, err
		}
		src, err := p.ToSource()
		if err != nil {
			return nil, nil, err
		}
		if len(trees) == 0 {
			sources["generated.go"] = string(src)
			pkg := p.MainPkg().Types
			pkg.MarkComplete()
			return pkg, sources, nil
		}
		// XGo only loads the Go symbols it needs. Check the joint package
		// to export the remaining declarations and validate Go bodies.
		lowered, err := p.AST()
		if err != nil {
			return nil, nil, err
		}
		// The interpreter sorts filenames. Run XGo init after all Go init
		// functions, without colliding with any existing file.
		last := m.fset.File(trees[len(trees)-1].Package).Name()
		sources[path.Base(last)+".generated.go"] = string(src)
		trees = append(trees, lowered.File)
	}
	cfg := types.Config{Sizes: typecheck.Sizes, Importer: m, GoVersion: m.template.module.Version(name)}
	pkg, err := cfg.Check(name, m.fset, trees, nil)
	return pkg, sources, err
}

// Do not edit shared export data or a host importer's package. All other
// runtime symbols retain their original object and type identities.
func runtimeView(pkg *types.Package, target Target) *types.Package {
	view := types.NewPackage("runtime", "runtime")
	add := func(name, value string) {
		view.Scope().Insert(types.NewConst(token.NoPos, view, name, types.Typ[types.UntypedString], constant.MakeString(value)))
	}
	add("GOOS", target.GOOS)
	add("GOARCH", target.GOARCH)
	if pkg != nil {
		for _, name := range pkg.Scope().Names() {
			view.Scope().Insert(pkg.Scope().Lookup(name))
		}
	}
	view.MarkComplete()
	return view
}
