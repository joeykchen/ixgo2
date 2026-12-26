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

	"github.com/joeykchen/ixgo2/internal/sourcefs"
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
	readErr, parseErr error
}

// Source reuses both bytes and syntax. A nonempty marker skips parsing files
// without that text, returning a zero File until a later pass needs the tree.
func (i *Index) Source(pkg, name string, marker string) (File, error) {
	if path.Base(name) != name {
		return File{}, fmt.Errorf("invalid package source file %q", name)
	}
	key := fileKey{pkg, name}
	src, ok := i.files[key]
	if !ok {
		src.Data, src.readErr = read(i.Dirs[pkg], name)
		i.files[key] = src
	}
	if src.readErr != nil {
		return File{}, src.readErr
	}
	if marker != "" && !bytes.Contains(src.Data, []byte(marker)) {
		return File{}, nil
	}
	if src.Tree == nil && src.parseErr == nil {
		src.Tree, src.parseErr = parser.ParseFile(i.Positions, name, src.Data, parser.ParseComments|parser.SkipObjectResolution)
		i.files[key] = src
	}
	return src.File, src.parseErr
}

// Project records the exact script view while keeping Source's native AST intact.
func (i *Index) Project(pkg, name string, data []byte) error {
	tree, err := parser.ParseFile(i.Positions, name, data, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	if i.scripts == nil {
		i.scripts = make(map[fileKey]File)
	}
	i.scripts[fileKey{pkg, name}] = File{tree, data}
	return nil
}

// Script shares one view across import discovery, declaration indexing and emission.
func (i *Index) Script(pkg, name string) (File, error) {
	if f, ok := i.scripts[fileKey{pkg, name}]; ok {
		return f, nil
	}
	return i.Source(pkg, name, "")
}

func read(root fs.FS, name string) ([]byte, error) {
	if root == nil || module.CheckFilePath(name) != nil || strings.ContainsAny(name, "*?[]") || path.Ext(name) != ".go" {
		return nil, fmt.Errorf("invalid package source file %q", name)
	}
	return fs.ReadFile(root, name)
}

// Read parses a separate host-side file outside the native package index.
// With a build context it returns a zero File for excluded sources.
func Read(fset *token.FileSet, root fs.FS, name string, build *sourcefs.Context) (File, error) {
	base := path.Base(name)
	if build != nil && sourcefs.IgnoreGo(base, false) {
		return File{}, nil
	}
	data, err := read(root, name)
	if err != nil {
		return File{}, err
	}
	if build != nil {
		ok, err := build.MatchSource(base, data)
		if err != nil || !ok {
			return File{}, err
		}
	}
	tree, err := parser.ParseFile(fset, name, data, parser.SkipObjectResolution)
	return File{tree, data}, err
}
