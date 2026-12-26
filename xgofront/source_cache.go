package xgofront

import (
	"go/ast"
	"go/token"
	"maps"

	"github.com/joeykchen/ixgo2/internal/gofront"
)

// Keep private syntax for the previous successful build. Packages and type
// information are always fresh, including transitive imports and patches.
type sourceSnapshot struct {
	files     map[string]string
	positions []*token.File
	trees     []*ast.File
}

type sourceCache map[string]*sourceSnapshot

// A package may be imported only during the callback. Reserve its range
// before parsing the script but expose its files only on a cache hit.
func (c sourceCache) reserve(dst *token.FileSet) {
	if len(c) == 0 {
		return
	}
	base := dst.Base()
	for _, prev := range c {
		// ParseFiles assigns positions in filename order.
		last := prev.positions[len(prev.positions)-1]
		base = max(base, last.Base()+last.Size()+1)
	}
	advanceBase(dst, base)
}

func advanceBase(set *token.FileSet, base int) {
	if base > set.Base() {
		set.RemoveFile(set.AddFile("", base-1, 0))
	}
}

// Only go/types sees these trees. The entry and mixed Go/XGo packages
// need mutable syntax and therefore always use a nil graph.
func (g *exportGraph) parseGo(fset *token.FileSet, dir string, files map[string]string) ([]*ast.File, error) {
	if g == nil || len(files) == 0 {
		return gofront.ParseFiles(fset, dir, files)
	}
	prev := g.sources[dir]
	if prev != nil && maps.Equal(prev.files, files) {
		fset.AddExistingFiles(prev.positions...)
	} else {
		trees, err := gofront.ParseFiles(fset, dir, files)
		if err != nil {
			return nil, err
		}
		positions := make([]*token.File, len(trees))
		for i, tree := range trees {
			positions[i] = fset.File(tree.Package)
		}
		// The public Dependency maps may be edited in the callback.
		prev = &sourceSnapshot{maps.Clone(files), positions, trees}
	}
	g.exposed = true
	if g.next == nil {
		g.next = make(sourceCache)
	}
	g.next[dir] = prev
	return prev.trees, nil
}
