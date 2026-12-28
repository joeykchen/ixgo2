// Package xgofront lowers XGo scripts and class projects to Go in memory.
package xgofront

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"slices"

	"github.com/goplus/gogen"
	"github.com/goplus/mod/modfile"
	xast "github.com/goplus/xgo/ast"
	"github.com/goplus/xgo/cl"
	"github.com/goplus/xgo/parser"
	"github.com/goplus/xgo/parser/fsx/memfs"
	xtoken "github.com/goplus/xgo/token"
	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// Target selects Go source files and runtime platform constants.
type Target = buildcfg.Target

// Config defines the type environment. Its zero value compiles plain XGo
// without reading files or invoking external tools.
type Config struct {
	// Builtins declares unqualified host functions in the entry package.
	Builtins map[string]*types.Signature
	// GoxMod holds class declarations. If nil, use gox.mod in API, if present.
	GoxMod []byte
	// LookupClass overrides both gox.mod sources. Return a read-only
	// project for each recognized project or work extension.
	LookupClass func(ext string) (*modfile.Project, bool)
	// API is an optional trusted zip of indexed <import path>.ixapi
	// entries. Older archives may contain Go package definitions (.a).
	API []byte
	// GoSources supplies preselected Go files and optional patches on
	// demand. Non-nil files override directory contents. Native packages
	// retain their public declaration, importer or archive view.
	GoSources func(path string) (files, patch map[string]string)
	// SourceDirs overrides module directories and Importer by exact path.
	// Each build snapshots the map and reads Go or XGo files on demand.
	SourceDirs map[string]fs.FS
	// Declarations maps import paths to self-contained Go declarations for
	// native extensions. They are type information only. SourceDirs and
	// Importer take precedence. ExportCache reuses unchanged declarations.
	Declarations map[string]string
	// Importer supplies type-checked packages before archive lookup.
	Importer types.Importer
	// Package restricts the expected package name. Empty accepts any one package.
	Package string
	// Target defaults to the compiler host.
	Target Target
	// UseModuleVersion checks local packages against the go.mod language version.
	UseModuleVersion bool
	// BuildTags selects local Go dependency files.
	BuildTags []string
	// TrackSources records the selected entry files in Source.Matches.
	// The matcher can outlive the build and the export cache.
	TrackSources bool
	// Imports added by AddClassImport, keyed by the project's canonical extension.
	classImports map[string][]*modfile.Import
	classHooks   *classHooks
}

// Clone copies the mutable build inputs. File systems, type identities,
// importers and callbacks remain shared. AddClassImport already isolates
// edits to the private class import table.
func (c Config) Clone() Config {
	c.API = slices.Clone(c.API)
	c.GoxMod = slices.Clone(c.GoxMod)
	c.BuildTags = slices.Clone(c.BuildTags)
	return c.clonePackageMaps()
}

// Each compilation owns these maps for lazy imports. The archive and class
// metadata can be read in place without copying their bytes on every build.
func (c Config) clonePackageMaps() Config {
	c.Builtins = maps.Clone(c.Builtins)
	c.Declarations = maps.Clone(c.Declarations)
	c.SourceDirs = maps.Clone(c.SourceDirs)
	return c
}

// Source pairs a mutable Go tree with its original source locations.
type Source struct {
	module    buildcfg.Module
	Fset      *token.FileSet
	File      *ast.File
	goFiles   []*ast.File
	comments  map[ast.Stmt]*ast.CommentGroup
	builtins  map[string]*types.Signature
	constants map[string][]importConstant
	// Matches reports whether an edit keeps the selected entry files unchanged.
	// It is nil unless TrackSources was requested. The same caveats as
	// Config.SourceMatcher apply to dependencies and custom class lookups.
	Matches func(map[string][]byte) bool
	// InitImports records explicit XGo imports by package path, including
	// those removed by constant folding. The empty path denotes the entry.
	InitImports map[string][]string
	// Target records the platform used when lowering constant expressions.
	Target Target
	// Project is the read-only class declaration used for the root
	// project file, or nil for packages without one.
	Project *modfile.Project
	// ProjectClass is the script class name, which can differ from its base.
	ProjectClass string
	// Imports resolves packages in the same in-memory environment as XGo.
	Imports types.Importer
	// Declarations holds the native extension declarations used by this build.
	Declarations map[string]*types.Package
	// Dependencies records each source package by import path. Late imports
	// through Imports add entries after successful type checking.
	Dependencies map[string]Dependency
}

// ModuleVersion returns the module path and the selected Go language
// version. An empty version selects the current toolchain.
func (s *Source) ModuleVersion() (path, goVersion string) {
	return s.module.Path, s.module.GoVersion
}

// AST returns a fresh lowered tree without emitting or parsing Go source.
func (c Config) AST(files map[string][]byte) (*Source, error) {
	return sourceAST(c.Parse(files))
}

// Restore metadata expected by go/types without replacing source positions.
func (src *Source) prepareGoFile() {
	file := src.File
	pos := src.anchorOperations()
	file.Package = pos
	file.Imports = file.Imports[:0]
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			if d.Tok == token.VAR && d.Doc != nil {
				file.Comments = append(file.Comments, d.Doc)
			}
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					if !s.Name.Pos().IsValid() {
						s.Name.NamePos = pos
					}
				case *ast.ValueSpec:
					if d.Tok == token.VAR && s.Doc != nil {
						file.Comments = append(file.Comments, s.Doc)
					}
				case *ast.ImportSpec:
					file.Imports = append(file.Imports, s)
				}
			}
		case *ast.FuncDecl:
			if hasDirective(d.Doc, "//go:linkname") {
				file.Comments = append(file.Comments, d.Doc)
			}
			// main and init must have nil result lists.
			if d.Type.Results.NumFields() == 0 {
				d.Type.Results = nil
			}
		}
	}
}

// Generate renders a package as Go source, including XGo line directives.
func (c Config) Generate(files map[string][]byte) ([]byte, error) {
	p, err := c.Parse(files)
	if err != nil {
		return nil, err
	}
	return p.render(gogen.GeneratedHeader)
}

func recoverFrontend[T any](out *T, err *error) {
	if cause := recover(); cause != nil {
		var zero T
		*out, *err = zero, fmt.Errorf("XGo compile: %v", cause)
	}
}

// Parse lowers a single in-memory package. It ignores tests, subdirectories
// and assets. Reuse the result to inspect syntax and render source together.
func (c Config) Parse(files map[string][]byte) (*Package, error) {
	return c.parse(files, nil)
}

func (c Config) parse(files map[string][]byte, graph *exportGraph) (out *Package, err error) {
	defer recoverFrontend(&out, &err)
	b, err := c.newCompilation(graph, nil, buildcfg.Module{})
	if err != nil {
		return nil, err
	}
	return b.lowerEntry(files)
}

// Each build shares one class lookup and importer across all packages.
type compilation struct {
	fset      *token.FileSet
	lookup    classLookup
	track     classLookup
	entryName string
	builtins  map[string]*types.Signature
	template  Source // Shared import environment, copied before lowering each package.
	context   sourcefs.Context
}

func (c Config) newCompilation(graph *exportGraph, root fs.FS, module buildcfg.Module) (*compilation, error) {
	api, lookup, err := c.loadProjects(graph)
	if err != nil {
		return nil, err
	}
	c = c.clonePackageMaps()
	b := &compilation{
		fset: token.NewFileSet(), lookup: c.buildLookup(lookup),
		entryName: c.Package, builtins: c.Builtins,
	}
	if c.TrackSources {
		b.track = lookup
	}
	b.context, err = sourcefs.NewContext(c.Target, c.BuildTags)
	if err != nil {
		return nil, err
	}
	if api != nil || c.Importer != nil || len(c.Declarations) != 0 {
		b.template.constants = make(map[string][]importConstant)
	}
	b.template.InitImports = make(map[string][]string)
	b.template.module = module
	b.template.Target = Target{GOOS: b.context.GOOS, GOARCH: b.context.GOARCH}
	b.template.Imports, err = graph.imports(b.fset, api, c.Declarations)
	if err != nil {
		return nil, err
	}
	if module.Path != "" || len(c.SourceDirs) != 0 || c.GoSources != nil {
		b.template.Dependencies = make(map[string]Dependency)
	}
	if len(c.Declarations) != 0 {
		b.template.Declarations = make(Packages)
	}
	b.template.Imports = &loader{
		compilation: b, root: root, overrides: c.SourceDirs,
		explicit: c.GoSources, declarations: c.Declarations,
		host: c.Importer, exports: b.template.Imports, cache: Packages{}, graph: graph,
		classHooks: c.classHooks,
	}
	return b, nil
}

func (b *compilation) lower(pkgPath string, files map[string][]byte, snapshot map[string]string, goFiles ...*ast.File) (*Package, error) {
	const dir = "/project"
	var names []string
	data := make(map[string]string)
	for name, src := range files {
		if path.Ext(name) == ".go" || !b.lookup.accepts(name) {
			continue
		}
		names = append(names, name)
		text := string(src)
		data[path.Join(dir, name)] = text
		if snapshot != nil {
			snapshot[name] = text
		}
	}
	if len(files) == 1 && len(names) == 0 {
		return nil, fmt.Errorf("XGo parse: %w", parser.ErrUnknownFileKind)
	}
	slices.Sort(names)
	tree := memfs.New(map[string][]string{dir: names}, data)
	pkgs, err := parser.ParseFSDir(b.fset, tree, dir, parser.Config{
		ClassInfo: b.lookup.classInfo,
		Mode:      parser.ParseComments,
	})
	if err != nil {
		return nil, fmt.Errorf("XGo parse: %w", err)
	}
	pkg := pkgs[b.entryName]
	if pkgPath != "" || b.entryName == "" {
		if len(pkgs) != 1 {
			return nil, fmt.Errorf("expected one XGo package, found %d", len(pkgs))
		}
		for _, p := range pkgs {
			pkg = p
		}
	} else if len(pkgs) != 1 || pkg == nil {
		return nil, fmt.Errorf("expected one XGo %s package", b.entryName)
	}
	if len(goFiles) > 0 {
		pkg.GoFiles = make(map[string]*ast.File, len(goFiles))
		for _, file := range goFiles {
			name := b.fset.File(file.Package).Name()
			if file.Name.Name != pkg.Name {
				return nil, fmt.Errorf("%s: package %s differs from XGo package %s", name, file.Name.Name, pkg.Name)
			}
			pkg.GoFiles[name] = file
		}
	}
	src, err := b.prepareSource(pkg, pkgPath == "", goFiles)
	if err != nil {
		return nil, err
	}
	scope, err := builtinScope(pkgPath, pkg.Name, src.builtins)
	if err != nil {
		return nil, err
	}
	cfg := &cl.Config{
		Types: scope, Fset: b.fset, RelativeBase: dir,
		Importer: b.template.Imports, LookupClass: b.lookup,
	}
	var imports importRecorder
	for _, f := range pkg.Files {
		if len(f.Imports) != 0 {
			cfg.Recorder = &imports
			break
		}
	}
	generated, err := cl.NewPackage(pkgPath, pkg, cfg)
	if err != nil {
		return nil, fmt.Errorf("XGo compile: %w", err)
	}
	if len(imports) != 0 {
		src.InitImports[pkgPath] = imports
	}
	return &Package{generated: generated, src: src}, nil
}

// Only the entry package sees the host's unqualified functions. A local
// declaration supplies its own signature, but methods have a separate scope.
func (b *compilation) prepareSource(pkg *xast.Package, entry bool, goFiles []*ast.File) (Source, error) {
	src := b.template
	src.goFiles = goFiles
	if entry {
		src.builtins = b.builtins
		for _, file := range goFiles {
			for _, d := range file.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
					delete(src.builtins, fn.Name.Name)
				}
			}
		}
	}
	checked := make(map[*modfile.Project]bool)
	for name, file := range pkg.Files {
		if file.IsClass {
			p, _ := b.lookup.project(path.Base(name))
			if p != nil && len(p.Import) > 1 && !checked[p] {
				if err := checkClassImports(p.Class, p.Import, src.importedName); err != nil {
					return Source{}, err
				}
				checked[p] = true
			}
			if entry && file.IsProj {
				src.Project = p
				src.ProjectClass, _ = cl.GetFileClassType(file, name, b.lookup)
			}
		}
		if bytes.Contains(file.Code, []byte("//go:embed")) {
			if file.IsClass {
				extra, err := classEmbeds(name, file)
				if err != nil {
					return Source{}, err
				}
				if extra != nil {
					// A nested path cannot collide with a user entry file.
					pkg.Files[name+"/embed.xgo"] = extra
				}
			} else {
				preserveVarDocs(file)
			}
		}
		if file.IsClass || len(src.builtins) == 0 {
			continue
		}
		for _, d := range file.Decls {
			if f, ok := d.(*xast.FuncDecl); ok && f.Recv == nil && f.Name != nil {
				delete(src.builtins, f.Name.Name)
			}
		}
	}
	return src, nil
}

// Declare host functions in a private package scope.
func builtinScope(pkgPath, name string, builtins map[string]*types.Signature) (*types.Package, error) {
	if len(builtins) == 0 {
		return nil, nil
	}
	pkg := types.NewPackage(pkgPath, name)
	for id, sig := range builtins {
		if !token.IsIdentifier(id) || id == "_" || sig == nil || sig.Recv() != nil {
			return nil, fmt.Errorf("XGo compile: invalid builtin %q", id)
		}
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, id, sig))
	}
	return pkg, nil
}

type importFunc func(string) (*types.Package, error)

func (f importFunc) Import(path string) (*types.Package, error) { return f(path) }

// Packages adapts an in-memory package map to types.Importer. Each key
// is a Go import path and each value should be a complete type-checked package.
type Packages map[string]*types.Package

// Import returns a package by its complete import path.
func (p Packages) Import(path string) (*types.Package, error) {
	if pkg := p[path]; pkg != nil {
		return pkg, nil
	}
	return nil, fmt.Errorf("package %q not registered", path)
}

// The frontend emits one var declaration per spec, keeping only the
// declaration comment. Move grouped directives to their individual vars
// before lowering so their targets and original positions survive.
func preserveVarDocs(file *xast.File) {
	decls := make([]xast.Decl, 0, len(file.Decls))
	for _, d := range file.Decls {
		group, ok := d.(*xast.GenDecl)
		if !ok || group.Tok != xtoken.VAR || !group.Lparen.IsValid() ||
			!slices.ContainsFunc(group.Specs, func(s xast.Spec) bool { return s.(*xast.ValueSpec).Doc != nil }) {
			decls = append(decls, d)
			continue
		}
		for _, spec := range group.Specs {
			decls = append(decls, &xast.GenDecl{
				Tok: group.Tok, TokPos: group.TokPos,
				Doc: spec.(*xast.ValueSpec).Doc, Specs: []xast.Spec{spec},
			})
		}
	}
	file.Decls = decls
}
