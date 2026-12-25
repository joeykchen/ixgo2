package xgofront

import (
	"errors"
	"fmt"
	"go/types"
	"io/fs"
	"maps"
	"path"

	"github.com/joeykchen/ixgo2/internal/gofront"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// Module pairs an XGo entry package with the Go sources of its local
// dependencies. Supply each Sources entry as an ixgo2.SourcePackage.
type Module struct {
	*Package
	Sources map[string]map[string]string
}

// ParseModule loads an XGo entry package and its local dependencies from
// SourceDirs and the module declared in root's go.mod. Imported packages
// can mix Go and XGo files. Other imports use the importer and export data.
func (c Config) ParseModule(root fs.FS) (out *Module, err error) {
	defer recoverFrontend(&out, &err)
	pkg, err := c.parseRoot(root, true)
	if err != nil {
		return nil, err
	}
	return &Module{pkg, pkg.src.Dependencies}, nil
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
	name, err := sourcefs.ModulePath(root)
	if !requireModule && errors.Is(err, fs.ErrNotExist) {
		return c.ParseFS(root)
	}
	if err != nil {
		return nil, fmt.Errorf("XGo: %w", err)
	}
	b, err := c.newCompilation(nil, root, name)
	if err != nil {
		return nil, err
	}
	files, err := sourcefs.Read(root, b.lookup.accepts, b.tags)
	if err != nil {
		return nil, err
	}
	for file := range files {
		if path.Ext(file) == ".go" {
			return nil, fmt.Errorf("XGo entry package cannot contain Go files")
		}
	}
	return b.lower("", files)
}

// A loader shares package identities across Go and XGo imports.
type loader struct {
	*compilation
	root          fs.FS
	module        string
	overrides     map[string]fs.FS
	explicit      func(string) (files, patch map[string]string)
	declarations  map[string]string
	host, exports types.Importer
	cache         Packages
}

func (m *loader) sourceDir(name string) (fs.FS, error) {
	if dir, ok := m.overrides[name]; ok {
		if dir == nil {
			return nil, fmt.Errorf("XGo import %q: %w", name, fs.ErrInvalid)
		}
		return dir, nil
	}
	return sourcefs.LocalDir(m.root, m.module, name)
}

func (m *loader) Import(name string) (*types.Package, error) {
	if p, seen := m.cache[name]; seen {
		if p == nil {
			return nil, fmt.Errorf("import cycle through %q", name)
		}
		return p, nil
	}
	m.cache[name] = nil // Pending until the entire import chain succeeds.
	var files, patch map[string]string
	if m.explicit != nil {
		files, patch = m.explicit(name)
	}
	pkg, err := m.resolve(name, files)
	if err == nil && patch != nil && m.template.Dependencies[name] != nil {
		patch = maps.Clone(patch)
		pkg, err = m.extend(pkg, patch)
		if err == nil {
			m.template.DependencyPatches[name] = patch
		}
	}
	if err != nil {
		delete(m.cache, name)
		delete(m.template.Dependencies, name)
		delete(m.template.DependencyDirs, name)
		return nil, err
	}
	m.cache[name] = pkg
	return pkg, nil
}

func (m *loader) resolve(name string, files map[string]string) (*types.Package, error) {
	dir, err := m.sourceDir(name)
	if dir == nil && err == nil {
		if m.host != nil {
			if pkg, err := m.host.Import(name); err == nil && pkg != nil {
				return pkg, nil
			}
		}
		pkg, err := m.exports.Import(name)
		if _, ok := m.declarations[name]; ok {
			m.template.Declarations[name] = pkg
			return pkg, err
		}
		if err == nil || files == nil {
			return pkg, err
		}
	}
	var pkg *types.Package
	if files != nil {
		if len(files) == 0 {
			return nil, fmt.Errorf("no Go files in package %q", name)
		}
		files, dir = maps.Clone(files), nil
		trees, parseErr := gofront.ParseFiles(m.fset, name, files)
		if parseErr != nil {
			return nil, parseErr
		}
		cfg := m.boundConfig()
		pkg, err = cfg.Check(name, m.fset, trees, nil)
	} else if err == nil {
		pkg, files, err = m.load(name, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("XGo import %q: %w", name, err)
	}
	m.template.Dependencies[name], m.template.DependencyDirs[name] = files, dir
	return pkg, nil
}

// A bound body can refer to native functions provided only by the backend.
func (m *loader) boundConfig() types.Config {
	return types.Config{Sizes: typecheck.Sizes, Importer: m, IgnoreFuncBodies: true, DisableUnusedImportCheck: true}
}

func (m *loader) extend(base *types.Package, files map[string]string) (*types.Package, error) {
	name := base.Path()
	trees, err := gofront.ParseFiles(m.fset, name+"@patch", files)
	if err != nil {
		return nil, err
	}
	cfg := m.boundConfig()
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
	files, err := sourcefs.Read(dir, m.lookup.accepts, m.tags)
	if err != nil {
		return nil, nil, err
	}
	sources := make(map[string]string)
	for file, data := range files {
		if path.Ext(file) == ".go" {
			sources[file] = string(data)
			delete(files, file)
		}
	}
	trees, err := gofront.ParseFiles(m.fset, name, sources)
	if err != nil {
		return nil, nil, err
	}
	// A pre-generated package already includes the XGo declarations.
	if _, generated := sources["xgo_autogen.go"]; !generated && len(files) > 0 {
		p, err := m.lower(name, files, trees...)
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
	pkg, err := (&types.Config{Sizes: typecheck.Sizes, Importer: m}).Check(name, m.fset, trees, nil)
	return pkg, sources, err
}
