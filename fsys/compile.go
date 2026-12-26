// Package fsys compiles Go source trees from an io/fs filesystem.
package fsys

import (
	"errors"
	"io/fs"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Compile loads the package at root and resolves reachable imports under
// its go.mod. A tree without go.mod supplies only the entry package.
func Compile(root fs.FS, bindings ixgo2.Bindings) (*ixgo2.Program, error) {
	return CompileWithOptions(root, bindings, compiler.Options{})
}

// CompileWithOptions also accepts the regular compiler settings. An explicit
// SourcePackage binding wins over files. Imports outside the module use
// the caller's source loader and registered packages.
func CompileWithOptions(root fs.FS, bindings ixgo2.Bindings, opt compiler.Options) (*ixgo2.Program, error) {
	return compile(root, bindings, opt, nil)
}

type packageReader struct {
	ctx sourcefs.Context
}

func (r packageReader) read(dir fs.FS) (ixgo2.SourcePackage, error) {
	return sourcefs.ReadPackage[string](r.ctx, dir, nil, false)
}

type moduleLoader struct {
	root   fs.FS
	module string
	assets fs.FS
	tests  map[string]ixgo2.SourcePackage
	reader packageReader
}

func (l moduleLoader) open(name string) (ixgo2.SourcePackage, fs.FS, error) {
	if src := l.tests[name]; src != nil {
		return src, l.assets, nil
	}
	dir, err := sourcefs.LocalDir(l.root, l.module, name)
	if err != nil || dir == nil {
		return nil, nil, err
	}
	files, err := l.reader.read(dir)
	return files, dir, err
}

func (l moduleLoader) configure(opt compiler.Options, version string) compiler.Options {
	if l.tests != nil {
		// Initialize both test packages, even if the driver omits one.
		opt = opt.WithInitImports(map[string][]string{"": slices.Sorted(maps.Keys(l.tests))})
	}
	if l.module != "" || l.tests != nil {
		opt = opt.WithModule(l.module, version, l.open)
	}
	return opt
}

func compile(root fs.FS, bindings ixgo2.Bindings, opt compiler.Options, driver TestDriver) (*ixgo2.Program, error) {
	if root == nil {
		return nil, fs.ErrInvalid
	}
	module, err := sourcefs.ReadModule(root, opt.UseModuleVersion)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	ctx, err := sourcefs.NewContext(opt.Target, opt.BuildTags)
	if err != nil {
		return nil, err
	}

	reader := packageReader{ctx: ctx}
	var files ixgo2.SourcePackage
	var tests map[string]ixgo2.SourcePackage
	if driver == nil {
		files, err = reader.read(root)
	} else {
		files, tests, err = testSources(ctx, root, module.Path, bindings, driver)
	}
	if err != nil {
		return nil, err
	}

	if opt.Assets == nil {
		opt.Assets = root
	}
	loader := moduleLoader{root: root, module: module.Path, assets: opt.Assets, tests: tests, reader: reader}
	opt = loader.configure(opt, module.GoVersion)
	return opt.CompileFiles(files, bindings)
}
