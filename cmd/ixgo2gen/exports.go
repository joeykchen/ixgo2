package main

import (
	"fmt"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/internal/ixapi"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// exportFiles maps canonical Go import paths to compiler archives and source directories.
type exportFiles struct {
	*loader.Index
	archives map[string]string // packages included in the script API
	decls    map[string]declarationIndex
}

const xgoLibrary = modulePath + "/stdlib/xgolib"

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
		m.Base = xgoLibrary
		imports, err := exports.Preset(root, m.Base+"/imports", requested)
		if err != nil {
			return err
		}
		m.preset = imports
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
	return ixapi.Archive(files.Positions, files.Importer, files.paths(), metadata)
}
