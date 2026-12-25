package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// exportFiles maps canonical Go import paths to compiler archives and source directories.
type exportFiles struct {
	*loader.Index
	archives map[string]string // packages included in the script API
	decls    map[string]valueDecls
}

func newExports(build sourcefs.Context) exportFiles {
	return exportFiles{
		Index:    loader.New(build),
		archives: make(map[string]string),
		decls:    make(map[string]valueDecls),
	}
}

func (m *manifest) listExports(root string, paths []string, xgolib bool) (exportFiles, error) {
	exports := newExports(m.build)
	requested := m.importPaths(paths)
	if xgolib {
		m.Base = modulePath + "/stdlib/xgolib"
		preset := m.Base + "/imports"
		// Request local packages with the preset. Explicitly listing a
		// third-party preset dependency can require editing the host go.mod.
		mod, _ := sourcefs.ReadModule(os.DirFS(root), false)
		first := []string{preset}
		for _, path := range requested {
			if path == mod.Path || strings.HasPrefix(path, mod.Path+"/") {
				first = append(first, path)
			}
		}
		roots, err := exports.List(root, first)
		if err != nil {
			return exportFiles{}, err
		}
		for _, pkg := range roots {
			if pkg.ImportPath != preset {
				continue
			}
			m.Imports = append(m.Imports, pkg.Imports...)
			for _, path := range pkg.Imports {
				if err := exports.publish(path); err != nil {
					return exportFiles{}, err
				}
			}
		}
		for _, group := range m.Bindings {
			if exports.archives[group.Path] != "" {
				m.omit = append(m.omit, group.Path)
			}
		}
		// Promote explicit packages already indexed as dependencies. Leave
		// patterns and relative paths to go list for canonicalization.
		requested = slices.DeleteFunc(requested, func(path string) bool {
			if exports.Deps[path] == "" {
				return false
			}
			exports.archives[path] = exports.Deps[path]
			return true
		})
	}
	roots, err := exports.List(root, requested)
	if err != nil {
		return exportFiles{}, err
	}
	for _, pkg := range roots {
		if err := exports.publish(pkg.ImportPath); err != nil {
			return exportFiles{}, err
		}
	}
	return exports, nil
}

func (exports exportFiles) publish(path string) error {
	if exports.Deps[path] == "" {
		return fmt.Errorf("%s: no Go export data", path)
	}
	exports.archives[path] = exports.Deps[path]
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
	for _, path := range files.paths() {
		entry, err := archive.Create(path + ".a")
		if err != nil {
			return nil, err
		}
		if err := copyPackageDefinition(entry, files.archives[path]); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Go gc archives begin with the ar magic, then a 60-byte member header.
// Keep only __.PKGDEF, including its header as required by go/importer.
func copyPackageDefinition(dst io.Writer, filename string) error {
	src, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer src.Close()
	var header [8 + 60]byte
	if _, err := io.ReadFull(src, header[:]); err != nil {
		return err
	}
	if string(header[:8]) != "!<arch>\n" || strings.TrimSpace(string(header[8:24])) != "__.PKGDEF" {
		return fmt.Errorf("missing Go package definition in %s", filename)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(header[56:66])), 10, 64)
	if err != nil || size <= 0 {
		return fmt.Errorf("invalid package definition size in %s", filename)
	}
	if _, err := dst.Write(header[:]); err != nil {
		return err
	}
	_, err = io.CopyN(dst, src, size)
	return err
}
