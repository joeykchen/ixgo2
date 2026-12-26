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

func compileSources(selected map[string][]byte, modulePath string, bindings ixgo2.Bindings, driver TestDriver) (ixgo2.SourcePackage, map[string]ixgo2.SourcePackage, error) {
	if driver == nil {
		return sourcefs.Strings(selected), nil, nil
	}
	files, tests, err := testSources(selected, modulePath, bindings, driver)
	if err != nil {
		return nil, nil, err
	}
	return files, tests, nil
}

func moduleLoader(root fs.FS, ctx sourcefs.Context, modulePath string, tests map[string]ixgo2.SourcePackage, assets fs.FS) compiler.SourceLoader {
	return func(importPath string) (ixgo2.SourcePackage, fs.FS, error) {
		if src := tests[importPath]; src != nil {
			return src, assets, nil
		}
		dir, err := sourcefs.LocalDir(root, modulePath, importPath)
		if dir == nil {
			return nil, nil, err
		}
		src, err := ctx.Read(dir, nil, false)
		if err != nil {
			return nil, nil, err
		}
		return sourcefs.Strings(src), dir, nil
	}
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
	selected, err := ctx.Read(root, nil, driver != nil)
	if err != nil {
		return nil, err
	}
	if opt.Assets == nil {
		opt.Assets = root
	}
	files, tests, err := compileSources(selected, module.Path, bindings, driver)
	if err != nil {
		return nil, err
	}
	if driver != nil {
		// Initialize both test packages, even if the driver omits one.
		opt = opt.WithInitImports(map[string][]string{"": slices.Sorted(maps.Keys(tests))})
	}
	if module.Path != "" || tests != nil {
		assets := opt.Assets
		opt = opt.WithModule(module.Path, module.GoVersion, moduleLoader(root, ctx, module.Path, tests, assets))
	}
	return opt.CompileFiles(files, bindings)
}
