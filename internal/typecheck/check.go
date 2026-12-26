// Package typecheck defines the script ABI and Go type information shared by
// source compilers. It has no dependency on the runtime or a language frontend.
package typecheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"go/version"
	"strings"
)

// Sizes is the target layout even when compiling on a native host.
var Sizes = types.SizesFor("gc", "wasm")

// Declarations checks one self-contained file describing a native package.
// An importer is intentionally absent. The file must not depend on the
// importing script or the host's other packages.
func Declarations(files *token.FileSet, path, source string) (*types.Package, *token.File, error) {
	base := token.Pos(files.Base())
	f, err := parser.ParseFile(files, path+"/package.go", source, parser.SkipObjectResolution)
	file := files.File(base)
	var pkg *types.Package
	if err == nil {
		cfg := types.Config{Sizes: Sizes, IgnoreFuncBodies: true}
		pkg, err = cfg.Check(path, files, []*ast.File{f}, nil)
	}
	// An optional import can fail without aborting the compilation.
	if err != nil && file != nil {
		files.RemoveFile(file)
		return nil, nil, err
	}
	return pkg, file, err
}

// NewInfo creates the tables used for package checking and specialization.
func NewInfo() *types.Info {
	return &types.Info{
		Implicits:  map[ast.Node]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Scopes:     map[ast.Node]*types.Scope{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
}

// Check checks one package in a fresh scope supplied by the caller.
// Predeclared host bindings must be inserted into pkg before checking.
func Check(fset *token.FileSet, files []*ast.File, pkg *types.Package, imports types.Importer, allowUnused bool, goVersion string) (*types.Info, error) {
	info := NewInfo()
	// A file constraint can select older loop semantics even without a module.
	info.FileVersions = make(map[*ast.File]string, len(files))
	if err := CheckInto(fset, files, pkg, imports, allowUnused, goVersion, info); err != nil {
		return nil, err
	}
	return info, nil
}

// CheckInto checks the entire package but records only the requested type facts.
func CheckInto(fset *token.FileSet, files []*ast.File, pkg *types.Package, imports types.Importer, allowUnused bool, goVersion string, info *types.Info) error {
	if goVersion != "" && !version.IsValid(goVersion) {
		return fmt.Errorf("invalid Go language version %q", goVersion)
	}
	cfg := types.Config{Importer: imports, Sizes: Sizes, GoVersion: goVersion}
	var first error
	if allowUnused {
		cfg.DisableUnusedImportCheck = true
		cfg.Error = func(err error) {
			if e, ok := err.(types.Error); ok && e.Soft && strings.HasPrefix(e.Msg, "declared and not used: ") {
				return
			}
			if first == nil {
				first = err
			}
		}
	}
	err := types.NewChecker(&cfg, fset, pkg, info).Files(files)
	if allowUnused {
		return first
	}
	return err
}
