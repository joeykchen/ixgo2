// Package fsys compiles Go source trees from an io/fs filesystem.
package fsys

import (
	"errors"
	"io/fs"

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
	if module.Path != "" {
		opt = opt.WithModule(module.Path, module.GoVersion)
		fallback := opt.ImportSource
		opt.ImportSource = func(path string) (ixgo2.SourcePackage, fs.FS, error) {
			dir, err := sourcefs.LocalDir(root, module.Path, path)
			if dir == nil {
				if err == nil && fallback != nil {
					return fallback(path)
				}
				return nil, nil, err
			}
			src, err := ctx.Read(dir, nil, false)
			if err != nil {
				return nil, nil, err
			}
			return sourcefs.Strings(src), dir, nil
		}
	}
	if driver != nil {
		return compileDriver(selected, module.Path, bindings, opt, driver)
	}
	return opt.CompileFiles(sourcefs.Strings(selected), bindings)
}
