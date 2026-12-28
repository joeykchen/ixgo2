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

type compileLoader struct {
	root, assets fs.FS
	module       string
	ctx          sourcefs.Context
	tests        map[string]ixgo2.SourcePackage
}

func (l *compileLoader) read(dir fs.FS) (ixgo2.SourcePackage, error) {
	return sourcefs.ReadPackage[string](l.ctx, dir, nil, false)
}

// The synthetic test packages share entry assets. Local imports use their
// own directories and never include tests, even in a test build.
func (l *compileLoader) open(name string) (ixgo2.SourcePackage, fs.FS, error) {
	if src := l.tests[name]; src != nil {
		return src, l.assets, nil
	}
	dir, err := sourcefs.LocalDir(l.root, l.module, name)
	if err != nil || dir == nil {
		return nil, nil, err
	}
	files, err := l.read(dir)
	return files, dir, err
}

// A build snapshots its module and file selection once, before a test
// driver or an import callback can change the caller's configuration.
func compile(root fs.FS, bindings ixgo2.Bindings, opt compiler.Options, driver TestDriver) (*ixgo2.Program, error) {
	if root == nil {
		return nil, fs.ErrInvalid
	}
	mod, err := sourcefs.ReadModule(root, opt.UseModuleVersion)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ctx, err := sourcefs.NewContext(opt.Target, opt.BuildTags)
	if err != nil {
		return nil, err
	}
	if opt.Assets == nil {
		opt.Assets = root
	}
	l := compileLoader{root: root, assets: opt.Assets, module: mod.Path, ctx: ctx}
	var files ixgo2.SourcePackage
	if driver == nil {
		files, err = l.read(root)
	} else {
		files, l.tests, err = l.testSources(bindings, driver)
	}
	if err != nil {
		return nil, err
	}
	if l.tests != nil {
		// Initialize both test packages, even if the driver omits one.
		opt = opt.WithInitImports(map[string][]string{"": slices.Sorted(maps.Keys(l.tests))})
	}
	if mod.Path != "" || l.tests != nil {
		opt = opt.WithModule(mod.Path, mod.GoVersion, l.open)
	}
	return opt.CompileFiles(files, bindings)
}
