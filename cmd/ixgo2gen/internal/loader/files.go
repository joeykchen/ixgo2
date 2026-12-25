// Package loader reads the Go files selected for one generator invocation.
package loader

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"strings"

	"golang.org/x/mod/module"
)

// File and its syntax tree belong to one build. Consumers must not modify them.
type File struct {
	Tree *ast.File
	Data []byte
}

type fileKey struct{ pkg, name string }

type cachedFile struct {
	File
	err error
}

// Index is shared by the sequential discovery passes for one target.
type Index struct {
	Positions *token.FileSet
	Dirs      map[string]fs.FS
	GoFiles   map[string][]string
	files     map[fileKey]cachedFile
}

func New() *Index {
	return &Index{
		Positions: token.NewFileSet(), Dirs: make(map[string]fs.FS),
		GoFiles: make(map[string][]string), files: make(map[fileKey]cachedFile),
	}
}

// Source reuses both bytes and syntax. A nonempty marker skips parsing files
// without that text, returning a zero File until a later pass needs the tree.
func (i *Index) Source(pkg, name string, marker string) (File, error) {
	key := fileKey{pkg, name}
	src, ok := i.files[key]
	if !ok {
		src.Data, src.err = read(i.Dirs[pkg], name)
		i.files[key] = src
	}
	if src.err != nil {
		return File{}, src.err
	}
	if marker != "" && !bytes.Contains(src.Data, []byte(marker)) {
		return File{}, nil
	}
	if src.Tree == nil {
		src.Tree, src.err = parser.ParseFile(i.Positions, name, src.Data, parser.ParseComments|parser.SkipObjectResolution)
		i.files[key] = src
	}
	return src.File, src.err
}

func read(root fs.FS, name string) ([]byte, error) {
	if root == nil || module.CheckFilePath(name) != nil || strings.ContainsAny(name, "*?[]") || path.Ext(name) != ".go" {
		return nil, fmt.Errorf("invalid package source file %q", name)
	}
	return fs.ReadFile(root, name)
}

// Read parses a separate host-side file outside the native package index.
func Read(fset *token.FileSet, root fs.FS, name string) (File, error) {
	data, err := read(root, name)
	if err != nil {
		return File{}, err
	}
	tree, err := parser.ParseFile(fset, name, data, parser.SkipObjectResolution)
	return File{tree, data}, err
}
