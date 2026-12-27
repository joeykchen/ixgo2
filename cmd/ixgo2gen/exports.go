package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"golang.org/x/tools/go/gcexportdata"
)

// exportFiles maps canonical Go import paths to compiler archives and source directories.
type exportFiles struct {
	*loader.Index
	archives map[string]string // packages included in the script API
	decls    map[string]declarationIndex
}

func newExports(build sourcefs.Context) exportFiles {
	return exportFiles{
		Index:    loader.New(build),
		archives: make(map[string]string),
		decls:    make(map[string]declarationIndex),
	}
}

func (m *manifest) listExports(exports exportFiles, root string, paths []string, xgolib bool) error {
	requested := m.importPaths(paths)
	if xgolib {
		m.Base = modulePath + "/stdlib/xgolib"
		imports, err := exports.Preset(root, m.Base+"/imports", requested)
		if err != nil {
			return err
		}
		m.Imports = append(m.Imports, imports...)
		if err := exports.publish(imports...); err != nil {
			return err
		}
		for _, group := range m.Bindings {
			if exports.archives[group.Path] != "" {
				m.omit = append(m.omit, group.Path)
			}
		}
	}
	selected, err := exports.Resolve(root, requested)
	if err != nil {
		return err
	}
	return exports.publish(selected...)
}

func (exports exportFiles) publish(paths ...string) error {
	for _, path := range paths {
		archive := exports.Deps[path]
		if archive == "" {
			return fmt.Errorf("%s: no Go export data", path)
		}
		exports.archives[path] = archive
	}
	return nil
}

func (files exportFiles) paths() []string {
	return slices.Sorted(maps.Keys(files.archives))
}

func (files exportFiles) archive(metadata []byte) ([]byte, error) {
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	if metadata != nil {
		meta, err := archive.Create("gox.mod")
		if err != nil {
			return nil, err
		}
		if _, err = meta.Write(metadata); err != nil {
			return nil, err
		}
	}
	pkgs, positions, err := files.apiPackages()
	if err != nil {
		return nil, err
	}
	for _, pkg := range pkgs {
		entry, err := archive.Create(pkg.Path() + ".ixapi")
		if err != nil {
			return nil, err
		}
		if err := gcexportdata.Write(entry, positions, pkg); err != nil {
			return nil, fmt.Errorf("%s: %w", pkg.Path(), err)
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// A referenced type may be decoded before its own package is imported.
// Give every entry the positions of all granted packages so import order
// cannot change diagnostics. Omit unrelated dependency paths.
func (files exportFiles) apiPackages() ([]*types.Package, *token.FileSet, error) {
	pkgs := make([]*types.Package, 0, len(files.archives))
	positions := token.NewFileSet()
	seen := make(map[*token.File]bool)
	add := func(obj types.Object) {
		if file := files.Positions.File(obj.Pos()); file != nil && !seen[file] {
			seen[file] = true
			positions.AddExistingFiles(file)
		}
	}
	for _, path := range files.paths() {
		pkg, err := files.Import(path)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		pkgs = append(pkgs, pkg)
		for _, name := range pkg.Scope().Names() {
			obj := pkg.Scope().Lookup(name)
			add(obj)
			if n, ok := obj.Type().(*types.Named); ok && n.Obj() == obj {
				for m := range n.Methods() {
					add(m)
				}
			}
		}
	}
	return pkgs, positions, nil
}
