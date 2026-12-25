package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// exportFiles maps canonical Go import paths to compiler archives and source directories.
type exportFiles struct {
	build sourcefs.Context
	types.Importer
	positions *token.FileSet
	sizes     types.Sizes
	archives  map[string]string // packages included in the script API
	deps      map[string]string // full go list -deps index for generation
	dirs      map[string]fs.FS
	goFiles   map[string][]string
	decls     map[string]valueDecls
}

func newExports(build sourcefs.Context) exportFiles {
	return exportFiles{
		build:     build,
		positions: token.NewFileSet(),
		sizes:     types.SizesFor("gc", build.GOARCH),
		archives:  make(map[string]string),
		deps:      make(map[string]string),
		dirs:      make(map[string]fs.FS),
		goFiles:   make(map[string][]string),
		decls:     make(map[string]valueDecls),
	}
}

func (m *manifest) listExports(root string, paths []string, xgolib bool) (exportFiles, error) {
	exports := newExports(m.build)
	requested := m.importPaths(paths)
	if xgolib {
		// Query the library as a dependency of ixgo2. Asking for each
		// package directly would require an extra go.mod entry in the host.
		m.Base = modulePath + "/stdlib/xgolib"
		if err := exports.index(root, []string{m.Base + "/imports"}, true); err != nil {
			return exportFiles{}, err
		}
		m.Imports = append(m.Imports, exports.paths()...)
		for _, group := range m.Bindings {
			if exports.archives[group.Path] != "" {
				// Even a single .go file replaces the entire package grant.
				m.omit = append(m.omit, group.Path)
			}
		}
		requested = slices.DeleteFunc(requested, func(p string) bool { return exports.archives[p] != "" })
	}
	if len(requested) > 0 {
		if err := exports.index(root, requested, false); err != nil {
			return exportFiles{}, err
		}
	}
	// Keep one type universe for source checks, discovery and emission.
	deps := exports.deps
	exports.Importer = importer.ForCompiler(exports.positions, "gc", func(path string) (io.ReadCloser, error) {
		filename := deps[path]
		if filename == "" {
			return nil, fmt.Errorf("missing export data for %q", path)
		}
		return os.Open(filename)
	})
	return exports, nil
}

// Publish the requested packages, or only their direct imports for a library.
func (exports exportFiles) index(root string, imports []string, direct bool) error {
	selected, err := exports.load(root, imports, direct)
	if err != nil {
		return err
	}
	for _, path := range selected {
		if exports.deps[path] == "" {
			return fmt.Errorf("%s: no Go export data", path)
		}
		exports.archives[path] = exports.deps[path]
	}
	return nil
}

func (exports exportFiles) load(root string, imports []string, direct bool) ([]string, error) {
	// Strip machine paths and disable inlining. The type importer needs no
	// native object code, linker data, or inlined function bodies.
	args := []string{"list", "-mod=readonly", "-trimpath", "-gcflags=all=-l", "-export", "-deps", "-json=ImportPath,Export,Dir,GoFiles,DepOnly,Imports"}
	goos, arch := exports.build.GOOS, exports.build.GOARCH
	if tags := exports.build.BuildTags; len(tags) != 0 {
		args = append(args, "-tags="+strings.Join(tags, ","))
	}
	cmd := exec.Command("go", append(args, imports...)...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0")
	// Honor an explicit workspace without picking up an unrelated parent go.work.
	if work := os.Getenv("GOWORK"); work == "" || work == "auto" {
		cmd.Env = append(cmd.Env, "GOWORK=off")
	}
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list for %s/%s: %w", goos, arch, err)
	}
	var selected []string
	list := json.NewDecoder(bytes.NewReader(data))
	for list.More() {
		var pkg struct {
			ImportPath, Export, Dir string
			GoFiles, Imports        []string
			DepOnly                 bool
		}
		if err := list.Decode(&pkg); err != nil {
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		// Re-exported types may have methods in a dependency. Index its
		// sources without granting an import or adding it to the archive.
		if pkg.Dir != "" {
			exports.dirs[pkg.ImportPath] = os.DirFS(pkg.Dir)
			exports.goFiles[pkg.ImportPath] = pkg.GoFiles
		}
		exports.deps[pkg.ImportPath] = pkg.Export
		if pkg.DepOnly {
			continue
		}
		if direct {
			selected = append(selected, pkg.Imports...)
		} else {
			selected = append(selected, pkg.ImportPath)
		}
	}
	return selected, nil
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
