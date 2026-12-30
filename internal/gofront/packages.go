// Package gofront prepares Go source packages for checking and lowering.
// Host bindings are opaque here. Only source imports determine ordering.
package gofront

import (
	"container/heap"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

// ParseFiles preserves filename order and comments required by directives.
func ParseFiles(fs *token.FileSet, dir string, files map[string]string) ([]*ast.File, error) {
	names := slices.AppendSeq(make([]string, 0, len(files)), maps.Keys(files))
	slices.Sort(names)
	pkg := make([]*ast.File, len(names))
	for i, name := range names {
		source := files[name]
		mode := parser.SkipObjectResolution
		if strings.Contains(source, "//go:embed") || strings.Contains(source, "//go:linkname") {
			mode |= parser.ParseComments
		}
		if dir != "" {
			name = path.Join(dir, name)
		}
		file, err := parser.ParseFile(fs, name, source, mode)
		if err != nil {
			return nil, err
		}
		pkg[i] = file
	}
	return pkg, nil
}

// Package contains a base layer and an optional patch under one import path.
type Package[B any] struct {
	Path         string
	Files, Patch []*ast.File
	Bindings     B
	deps         []string
	remaining    int
	importers    []*Package[B]
}

// Parse checks the package names before resolving imports. Self-imports
// in an extension or patch refer to the previous layer.
func Parse[B any](fset *token.FileSet, name string, src map[string]string, extension bool) (*Package[B], error) {
	u := &Package[B]{Path: name}
	if len(src) == 0 {
		return nil, fmt.Errorf("no Go files in package %q", name)
	}
	parsed, err := ParseFiles(fset, name, src)
	if err != nil {
		return nil, err
	}
	u.Files = parsed
	packageName := parsed[0].Name.Name
	// Native extensions and patches can refer to the preceding scope.
	var self string
	if extension {
		if packageName != path.Base(name) {
			return nil, fmt.Errorf("%s: expected package %s", name, path.Base(name))
		}
		self = name
	}
	u.deps = appendImports(nil, parsed, self)
	return u, nil
}

// AddPatch parses a second layer whose self-import sees the base.
func (u *Package[B]) AddPatch(fset *token.FileSet, patchFiles map[string]string) error {
	name := u.Path
	packageName := u.Files[0].Name.Name
	if len(patchFiles) == 0 {
		return fmt.Errorf("empty patch for %q", name)
	}
	patch, err := ParseFiles(fset, name+"@patch", patchFiles)
	if err != nil {
		return err
	}
	if patch[0].Name.Name != packageName {
		return fmt.Errorf("patch for %q must declare package %s", name, packageName)
	}
	u.Patch = patch
	u.deps = appendImports(u.deps, patch, name)
	return nil
}

func appendImports(paths []string, files []*ast.File, self string) []string {
	for _, f := range files {
		for _, imp := range f.Imports {
			name, _ := strconv.Unquote(imp.Path.Value)
			if self == "" || name != self {
				paths = append(paths, name)
			}
		}
	}
	return paths
}

// Graph contains only reachable packages with source files.
type Graph[B any] map[string]*Package[B]

// Imports records reachable paths, including native packages without source.
// Resolve fills an initially empty set. Only membership matters after loading.
type Imports map[string]int

func (m Imports) Has(name string) bool { return m[name] != 0 }

// Resolve loads each import once in first-seen order. An edge is recorded
// once per importer, even when files, patches and initialization repeat it.
func Resolve[B any](files []*ast.File, initImports map[string][]string, reached Imports, load func(string) (*Package[B], error)) (Graph[B], error) {
	pending := Graph[B]{}
	roots := append(appendImports(nil, files, ""), initImports[""]...)
	queue := roots[:0] // The entry's unique edges are also the initial queue.

	var importer int
	// Each importer has a unique, nonzero position. Remembering the latest
	// one also identifies duplicates within the current list of edges.
	enqueue := func(deps []string) []string {
		importer++
		out := deps[:0]
		for _, name := range deps {
			switch reached[name] {
			case importer:
				continue
			case 0:
				queue = append(queue, name)
			}
			reached[name] = importer
			out = append(out, name)
		}
		return out
	}
	enqueue(roots)
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		u, err := load(name)
		if err != nil {
			return nil, err
		}
		if u != nil {
			u.deps = enqueue(append(u.deps, initImports[name]...))
			pending[name] = u
		}
	}
	return pending, nil
}

type readyQueue[B any] []*Package[B]

func (q readyQueue[B]) Len() int           { return len(q) }
func (q readyQueue[B]) Less(i, j int) bool { return q[i].Path < q[j].Path }
func (q readyQueue[B]) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *readyQueue[B]) Push(x any)        { *q = append(*q, x.(*Package[B])) }
func (q *readyQueue[B]) Pop() any {
	i := len(*q) - 1
	u := (*q)[i]
	(*q)[i] = nil
	*q = (*q)[:i]
	return u
}

// Visit consumes the graph in initialization order. A package that becomes
// ready can precede every other package already waiting.
func (pending Graph[B]) Visit(compile func(*Package[B]) error) error {
	if len(pending) == 0 {
		return nil
	}
	var ready readyQueue[B]
	for _, u := range pending {
		for _, dep := range u.deps {
			if src := pending[dep]; src != nil {
				src.importers = append(src.importers, u)
				u.remaining++
			}
		}
		if u.remaining == 0 {
			ready = append(ready, u)
		}
	}
	heap.Init(&ready)
	for ready.Len() > 0 {
		u := heap.Pop(&ready).(*Package[B])
		if err := compile(u); err != nil {
			return err
		}
		delete(pending, u.Path)
		for _, next := range u.importers {
			next.remaining--
			if next.remaining == 0 {
				heap.Push(&ready, next)
			}
		}
	}
	if len(pending) > 0 {
		return fmt.Errorf("import cycle among %v", slices.Sorted(maps.Keys(pending)))
	}
	return nil
}

// Keep the original scope for self-imports. Copying its declarations into
// the extension preserves object identity and rejects duplicate names.
func Extend(base *types.Package) *types.Package {
	base.MarkComplete()
	ext := types.NewPackage(base.Path(), base.Name())
	for _, name := range base.Scope().Names() {
		ext.Scope().Insert(base.Scope().Lookup(name))
	}
	return ext
}
