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

func readPackage[T string | []byte](ctx sourcefs.Context, dir fs.FS, tests bool) (map[string]T, error) {
	return sourcefs.ReadPackage[T](ctx, dir, nil, tests)
}

func (r packageReader) read(dir fs.FS) (ixgo2.SourcePackage, error) {
	return readPackage[string](r.ctx, dir, false)
}

func (r packageReader) readTests(dir fs.FS) (map[string][]byte, error) {
	return readPackage[[]byte](r.ctx, dir, true)
}

type compileLoader struct {
	root    fs.FS
	module  string
	version string
	reader  packageReader
}

func newCompileLoader(root fs.FS, opt compiler.Options) (compileLoader, error) {
	if root == nil {
		return compileLoader{}, fs.ErrInvalid
	}
	module, err := sourcefs.ReadModule(root, opt.UseModuleVersion)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return compileLoader{}, err
	}
	ctx, err := sourcefs.NewContext(opt.Target, opt.BuildTags)
	if err != nil {
		return compileLoader{}, err
	}
	return compileLoader{
		root:    root,
		module:  module.Path,
		version: module.GoVersion,
		reader:  packageReader{ctx: ctx},
	}, nil
}

func (l compileLoader) readLocal(name string) (ixgo2.SourcePackage, fs.FS, error) {
	dir, err := sourcefs.LocalDir(l.root, l.module, name)
	if err != nil || dir == nil {
		return nil, nil, err
	}
	files, err := l.reader.read(dir)
	return files, dir, err
}

func (l compileLoader) readSources(root fs.FS, bindings ixgo2.Bindings, driver TestDriver) (ixgo2.SourcePackage, map[string]ixgo2.SourcePackage, error) {
	if driver == nil {
		files, err := l.reader.read(root)
		return files, nil, err
	}
	return testSources(l.reader, root, l.module, bindings, driver)
}

type moduleLoader struct {
	compileLoader
	assets fs.FS
	tests  map[string]ixgo2.SourcePackage
}

func (l moduleLoader) open(name string) (ixgo2.SourcePackage, fs.FS, error) {
	if src := l.tests[name]; src != nil {
		return src, l.assets, nil
	}
	return l.compileLoader.readLocal(name)
}

func (l moduleLoader) configure(opt compiler.Options) compiler.Options {
	if l.module == "" && l.tests == nil {
		return opt
	}
	if l.tests != nil {
		// Initialize both test packages, even if the driver omits one.
		opt = opt.WithInitImports(map[string][]string{"": slices.Sorted(maps.Keys(l.tests))})
	}
	return opt.WithModule(l.module, l.version, l.open)
}

func compile(root fs.FS, bindings ixgo2.Bindings, opt compiler.Options, driver TestDriver) (*ixgo2.Program, error) {
	loader, err := newCompileLoader(root, opt)
	if err != nil {
		return nil, err
	}
	files, tests, err := loader.readSources(root, bindings, driver)
	if err != nil {
		return nil, err
	}

	if opt.Assets == nil {
		opt.Assets = root
	}
	modules := moduleLoader{compileLoader: loader, assets: opt.Assets, tests: tests}
	opt = modules.configure(opt)
	return opt.CompileFiles(files, bindings)
}
