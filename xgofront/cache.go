package xgofront

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"sync"

	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// ExportCache keeps one archive's type graph for repeated compilations. Its
// zero value is ready for use. Use separate caches for independent workers.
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
	decls     map[string]declaration
	constants map[string][]importConstant
}

type declaration struct {
	source string
	file   *token.File
	pkg    *types.Package
}

// WithAST passes a fresh, mutable tree to use. Treat imported packages as
// read-only and retain neither them nor the importer. XGo initializes overloads
// on imported types, so calls serialize and must not reenter the same cache.
//
// Changing API bytes or target replaces the graph. SourceDirs uses a fresh loader
// on top of the cached archive on every build. A custom importer or a builtin
// with an external type identity bypasses the cache.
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
		if len(decls) == 0 {
			return archiveImporter(dst, api)
		}
		g = &exportGraph{files: dst}
	}
	if g.importer == nil {
		imp, err := archiveImporter(g.files, api)
		if err != nil {
			return nil, err
		}
		g.importer = imp
	}
	// A different extension must not invalidate the framework archive or
	// retain old declaration files after the host removes or replaces it.
	for path, prev := range g.decls {
		if decls[path] != prev.source {
			g.files.RemoveFile(prev.file)
			delete(g.decls, path)
		}
	}
	resolve := func(path string) (*types.Package, error) {
		if src, ok := decls[path]; ok {
			return g.importDeclaration(path, src)
		}
		return g.importer.Import(path)
	}
	if g.files == dst {
		return importFunc(resolve), nil
	}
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
	return importFunc(func(path string) (*types.Package, error) {
		g.exposed = true
		if base := dst.Base(); g.files.Base() < base {
			g.files.RemoveFile(g.files.AddFile("", base-1, 0))
		}
		before := g.files.Base()
		pkg, err := resolve(path)
		if g.files.Base() != before {
			copyFiles()
		}
		return pkg, err
	}), nil
}

// Keeping declarations import-free means their type identity only depends
// on their own source. The VM links the corresponding bindings separately.
func (g *exportGraph) importDeclaration(path, src string) (*types.Package, error) {
	if prev, ok := g.decls[path]; ok {
		return prev.pkg, nil
	}
	pkg, file, err := typecheck.Declarations(g.files, path, src)
	if err != nil {
		return nil, err
	}
	if g.decls == nil {
		g.decls = make(map[string]declaration)
	}
	g.decls[path] = declaration{src, file, pkg}
	return pkg, nil
}

// XGo uses fmt to define builtins even for scripts with no explicit imports.
//
//go:generate go run ../cmd/ixgo2gen -o builtin.zip fmt embed
//go:generate go run ../cmd/ixgo2gen -o testdata/pipeline.zip -gox testdata/workflow/gox.mod ./testdata/pipeline
//go:embed builtin.zip
var builtin []byte

// The builtin archive index is read-only. Only an explicit ExportCache
// may share a gc importer across compilations.
var builtinAPI = sync.OnceValues(func() (*zip.Reader, error) {
	return zip.NewReader(bytes.NewReader(builtin), int64(len(builtin)))
})

func archiveImporter(fset *token.FileSet, api *zip.Reader) (types.Importer, error) {
	std, err := builtinAPI()
	if err != nil {
		return nil, err
	}
	return importer.ForCompiler(fset, "gc", func(name string) (io.ReadCloser, error) {
		for _, archive := range []*zip.Reader{api, std} {
			if archive == nil {
				continue
			}
			if r, err := archive.Open(name + ".a"); !errors.Is(err, fs.ErrNotExist) {
				return r, err
			}
		}
		return nil, unavailable(name)
	}), nil
}

type unavailable string

func (name unavailable) Error() string {
	return fmt.Sprintf("package %q unavailable in the XGo compiler", string(name))
}
