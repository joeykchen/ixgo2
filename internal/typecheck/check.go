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

// DeclarationName reads the package clause of an optional extension.
// Missing or malformed declarations keep their normal import-time diagnostics.
func DeclarationName(source string) string {
	if source == "" {
		return ""
	}
	f, err := parser.ParseFile(token.NewFileSet(), "", source, parser.PackageClauseOnly|parser.SkipObjectResolution)
	if err != nil {
		return ""
	}
	return f.Name.Name
}

// Declarations checks one self-contained file describing a native package.
// An importer is intentionally absent. The file must not depend on the
// importing script or the host's other packages.
func Declarations(files *token.FileSet, path, source string) (*types.Package, *token.File, error) {
	base := token.Pos(files.Base())
	f, err := parser.ParseFile(files, path+"/package.go", source, parser.SkipObjectResolution)
	file := files.File(base)
	var pkg *types.Package
	if err == nil {
		cfg := checkerConfig(nil, "")
		cfg.IgnoreFuncBodies = true
		pkg, err = checkPackage(&cfg, path, files, []*ast.File{f}, nil)
	}
	// An optional import can fail without aborting the compilation.
	if err != nil {
		discardFile(files, file)
		return nil, nil, err
	}
	return pkg, file, err
}

// DeclarationCache reuses self-contained declarations across builds. Keep
// independent caches for consumers that can mutate imported packages.
type DeclarationCache struct {
	entries map[string]declaration
}

type declaration struct {
	source string
	file   *token.File
	pkg    *types.Package
}

func (c *DeclarationCache) prune(files *token.FileSet, sources map[string]string) {
	for path, prev := range c.entries {
		if sources[path] != prev.source {
			discardFile(files, prev.file)
			delete(c.entries, path)
		}
	}
}

func discardFile(files *token.FileSet, file *token.File) {
	if files != nil && file != nil {
		files.RemoveFile(file)
	}
}

// Imports binds one build's declarations, evicting obsolete packages before
// any imports. Use the same file set throughout, or nil for detached checks.
func (c *DeclarationCache) Imports(files *token.FileSet, sources map[string]string, fallback types.Importer) func(string) (*types.Package, error) {
	c.prune(files, sources)
	return func(path string) (*types.Package, error) { return c.importPath(files, sources, fallback, path) }
}

func (c *DeclarationCache) importPath(files *token.FileSet, sources map[string]string, fallback types.Importer, path string) (*types.Package, error) {
	if prev, ok := c.entries[path]; ok {
		return prev.pkg, nil
	}
	source, ok := sources[path]
	if !ok && fallback != nil {
		return fallback.Import(path)
	}
	set, retain := files, files != nil
	if set == nil {
		set = token.NewFileSet()
	}
	pkg, file, err := Declarations(set, path, source)
	if err != nil {
		return nil, err
	}
	if !retain {
		file = nil // Detached packages need no retained position table.
	}
	if c.entries == nil {
		c.entries = make(map[string]declaration)
	}
	c.entries[path] = declaration{source, file, pkg}
	return pkg, nil
}

// NewInfo creates the tables used for package checking and specialization.
func NewInfo() *types.Info {
	info := new(types.Info)
	initInfo(info)
	return info
}

// ReuseInfo clears an unshared result or returns nil for large tables.
// Clearing an oversized map would penalize every subsequent small import.
func ReuseInfo(info *types.Info) *types.Info {
	const maxEntries = 64
	if max(len(info.Types), len(info.Defs), len(info.Uses), len(info.Selections),
		len(info.Scopes), len(info.Implicits), len(info.Instances), len(info.FileVersions)) > maxEntries {
		return nil
	}
	clearInfo(info)
	return info
}

func initInfo(info *types.Info) {
	info.Implicits = map[ast.Node]types.Object{}
	info.Selections = map[*ast.SelectorExpr]*types.Selection{}
	info.Types = map[ast.Expr]types.TypeAndValue{}
	info.Defs = map[*ast.Ident]types.Object{}
	info.Uses = map[*ast.Ident]types.Object{}
	info.Scopes = map[ast.Node]*types.Scope{}
	info.Instances = map[*ast.Ident]types.Instance{}
}

func clearInfo(info *types.Info) {
	clear(info.Implicits)
	clear(info.Selections)
	clear(info.Types)
	clear(info.Defs)
	clear(info.Uses)
	clear(info.Scopes)
	clear(info.Instances)
	clear(info.FileVersions)
	info.InitOrder = nil
}

func checkPackage(cfg *types.Config, path string, files *token.FileSet, trees []*ast.File, info *types.Info) (*types.Package, error) {
	pkg := types.NewPackage(path, "")
	return pkg, types.NewChecker(cfg, files, pkg, info).Files(trees)
}

// Check checks a package in a fresh scope with any host bindings already
// installed. As in go/types, info selects which facts to record.
func Check(fset *token.FileSet, files []*ast.File, pkg *types.Package, imports types.Importer, info *types.Info, allowUnused bool, goVersion string) error {
	return CheckWith(fset, files, pkg, imports, info, allowUnused, goVersion, nil)
}

// CheckWith lets a compiler register native layouts and methods with the
// same checker before checking the package's own method declarations.
func CheckWith(fset *token.FileSet, files []*ast.File, pkg *types.Package, imports types.Importer, info *types.Info, allowUnused bool, goVersion string, prepare func(*types.Checker) error) error {
	if err := validGoVersion(goVersion); err != nil {
		return err
	}
	cfg := checkerConfig(imports, goVersion)
	var first error
	if allowUnused {
		cfg.DisableUnusedImportCheck = true
		cfg.Error = func(err error) {
			if !ignorableCheckError(err) && first == nil {
				first = err
			}
		}
	}
	checker := types.NewChecker(&cfg, fset, pkg, info)
	if prepare != nil {
		if err := prepare(checker); err != nil {
			return err
		}
	}
	err := checker.Files(files)
	if allowUnused {
		return first
	}
	return err
}

func validGoVersion(goVersion string) error {
	if goVersion != "" && !version.IsValid(goVersion) {
		return fmt.Errorf("invalid Go language version %q", goVersion)
	}
	return nil
}

func ignorableCheckError(err error) bool {
	e, ok := err.(types.Error)
	return ok && e.Soft && strings.HasPrefix(e.Msg, "declared and not used: ")
}

func checkerConfig(imports types.Importer, goVersion string) types.Config {
	return types.Config{Importer: imports, Sizes: Sizes, GoVersion: goVersion}
}
