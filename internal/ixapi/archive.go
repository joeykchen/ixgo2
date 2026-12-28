// Package ixapi writes the indexed package data consumed by the XGo frontend.
package ixapi

import (
	"archive/zip"
	"bytes"
	"fmt"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/gcexportdata"
)

const Suffix = ".ixapi"

// Archive writes the selected packages in the given order. positions and
// importer must refer to the same type universe.
func Archive(positions *token.FileSet, importer types.Importer, paths []string, metadata []byte) ([]byte, error) {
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
	pkgs, positions, err := packages(positions, importer, paths)
	if err != nil {
		return nil, err
	}
	for _, pkg := range pkgs {
		entry, err := archive.Create(pkg.Path() + Suffix)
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
func packages(files *token.FileSet, importer types.Importer, paths []string) ([]*types.Package, *token.FileSet, error) {
	pkgs := make([]*types.Package, 0, len(paths))
	positions := token.NewFileSet()
	add := func(obj types.Object) {
		if file := files.File(obj.Pos()); file != nil {
			positions.AddExistingFiles(file)
		}
	}
	for _, path := range paths {
		pkg, err := importer.Import(path)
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
