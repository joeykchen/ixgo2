package xgofront

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"go/token"
	"go/types"
	"io/fs"
	"sync"

	"github.com/joeykchen/ixgo2/internal/typecheck"
	"golang.org/x/tools/go/gcexportdata"
)

// ExportCache keeps one archive's type graph and the most recent pure Go
// dependency syntax. Its zero value is ready for use. Give independent
// workers separate caches.
// An ExportCache must not be copied after first use.
type ExportCache struct {
	mu    sync.Mutex
	graph *exportGraph
}

type exportGraph struct {
	target    Target
	api       []byte
	archive   *zip.Reader
	projects  projectIndex
	files     *token.FileSet
	importer  types.Importer
	exposed   bool // An import could have initialized overloads in this build.
	decls     typecheck.DeclarationCache
	constants map[string][]importConstant
	sources   sourceCache // private Go syntax from the last successful build
	next      sourceCache // only packages reached during this build
}

// WithAST passes a fresh, mutable tree to use. Treat imported packages as
// read-only and retain neither them nor the importer. XGo initializes overloads
// on imported types, so calls serialize and must not reenter the same cache.
//
// Changing API bytes or target replaces the graph. Each build reselects
// directory files and checks source packages in fresh Go type scopes. Only
// private syntax for identical Go inputs is reused. A custom importer or
// a builtin with external type identity bypasses the cache.
func (cache *ExportCache) WithAST(c Config, files map[string][]byte, use func(*Source) error) error {
	target, err := c.Target.Resolve()
	if err != nil {
		return err
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	var g *exportGraph
	if c.cacheable() {
		// Never publish a graph after a panic or partial initialization.
		g, cache.graph = cache.graph, nil
		if !g.matches(target, c.API) {
			g = &exportGraph{target: target, api: bytes.Clone(c.API), files: token.NewFileSet()}
		}
		g.exposed = false
		c.API = g.api
	}
	src, err := sourceAST(c.parse(files, g))
	if err != nil {
		// Syntax errors before the first import cannot affect package types.
		if g != nil && g.importer != nil && !g.exposed {
			cache.graph = g
		}
		return err
	}
	err = use(src)
	if err == nil && g != nil {
		g.sources, g.next = g.next, nil
		cache.graph = g
	}
	return err
}

// API is a mutable slice. Compare against the owned snapshot even when
// the backing array is unchanged. A non-nil empty archive is invalid.
func (g *exportGraph) matches(target Target, api []byte) bool {
	return g != nil && g.target == target && (g.api == nil) == (api == nil) && bytes.Equal(g.api, api)
}

// Builtin scopes are private to one build. Only signatures independent of
// host type identities may borrow the archive. Matching a named type by
// import path would conflate independently checked packages.
func (c Config) cacheable() bool {
	if c.Importer != nil {
		return false
	}
	for _, sig := range c.Builtins {
		if !packageIndependent(sig) {
			return false
		}
	}
	return true
}

func packageIndependent(t types.Type) bool {
	switch t := t.(type) {
	case *types.Basic:
		return true
	case interface {
		types.Type
		Obj() *types.TypeName
	}:
		obj := t.Obj()
		return obj.Type() == t && types.Universe.Lookup(obj.Name()) == obj
	case *types.Interface:
		return t.NumExplicitMethods() == 0 && t.NumEmbeddeds() == 0
	case *types.Struct:
		for f := range t.Fields() {
			if f.Pkg() != nil || !packageIndependent(f.Type()) {
				return false
			}
		}
		return true
	case *types.Map:
		return packageIndependent(t.Key()) && packageIndependent(t.Elem())
	case interface{ Elem() types.Type }:
		return packageIndependent(t.Elem())
	case *types.Signature:
		return t != nil && t.Recv() == nil && t.TypeParams().Len() == 0 &&
			packageIndependent(t.Params()) && packageIndependent(t.Results())
	case *types.Tuple:
		for v := range t.Variables() {
			if !packageIndependent(v.Type()) {
				return false
			}
		}
		return true
	}
	return false
}

func (g *exportGraph) open(data []byte) (*zip.Reader, error) {
	if data == nil {
		return nil, nil
	}
	if g != nil && g.archive != nil {
		return g.archive, nil
	}
	api, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("XGo API: %w", err)
	}
	if g != nil {
		g.archive = api
	}
	return api, nil
}

// Keep script files out of the cache. Advance the export base past each
// script before decoding more packages so their positions never overlap.
func (g *exportGraph) imports(dst *token.FileSet, api *zip.Reader, decls map[string]string) (types.Importer, error) {
	if g == nil {
		imp, err := archiveImporter(dst, api)
		if err != nil || len(decls) == 0 {
			return imp, err
		}
		var fresh typecheck.DeclarationCache
		return importFunc(fresh.Imports(dst, decls, imp)), nil
	}
	if g.importer == nil {
		imp, err := archiveImporter(g.files, api)
		if err != nil {
			return nil, err
		}
		g.importer = imp
	}
	resolve := g.decls.Imports(g.files, decls, g.importer)
	copyFiles := func() {
		base := dst.Base()
		g.files.Iterate(func(f *token.File) bool {
			if f.Base() >= base {
				dst.AddExistingFiles(f)
			}
			return true
		})
	}
	copyFiles()
	g.sources.reserve(dst)
	return importFunc(func(path string) (*types.Package, error) {
		g.exposed = true
		advanceBase(g.files, dst.Base())
		before := g.files.Base()
		pkg, err := resolve(path)
		if g.files.Base() != before {
			copyFiles()
		}
		return pkg, err
	}), nil
}

// XGo uses fmt to define builtins even for scripts with no explicit imports.
//
//go:generate go run ../cmd/ixgo2gen -o builtin.zip fmt embed
//go:generate go run ../cmd/ixgo2gen -o testdata/pipeline.zip -gox testdata/workflow/gox.mod ./testdata/pipeline
//go:embed builtin.zip
var builtin []byte

// The builtin archive index is read-only. Only an explicit ExportCache
// may share a package graph across compilations.
var builtinAPI = sync.OnceValues(func() (*zip.Reader, error) {
	return zip.NewReader(bytes.NewReader(builtin), int64(len(builtin)))
})

func archiveImporter(fset *token.FileSet, api *zip.Reader) (types.Importer, error) {
	std, err := builtinAPI()
	if err != nil {
		return nil, err
	}
	imports := make(Packages)
	return importFunc(func(name string) (*types.Package, error) {
		if name == "unsafe" {
			return types.Unsafe, nil
		}
		if pkg := imports[name]; pkg != nil && pkg.Complete() {
			return pkg, nil
		}
		for _, archive := range []*zip.Reader{api, std} {
			if archive == nil {
				continue
			}
			file, err := archive.Open(name + ".ixapi")
			if errors.Is(err, fs.ErrNotExist) {
				// Legacy archives stored the compiler's package definition.
				file, err = archive.Open(name + ".a")
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return nil, err
				}
				defer file.Close()
				r, err := gcexportdata.NewReader(file)
				if err != nil {
					return nil, err
				}
				return gcexportdata.Read(r, fset, imports, name)
			}
			if err != nil {
				return nil, err
			}
			defer file.Close()
			return gcexportdata.Read(file, fset, imports, name)
		}
		return nil, unavailable(name)
	}), nil
}

type unavailable string

func (name unavailable) Error() string {
	return fmt.Sprintf("package %q unavailable in the XGo compiler", string(name))
}
