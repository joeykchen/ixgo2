package loader

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// Index is shared by the sequential discovery passes for one target.
type Index struct {
	types.Importer
	Build     sourcefs.Context
	Overlay   string // optional go list overlay for outputs needed by the framework
	Sizes     types.Sizes
	Positions *token.FileSet
	Deps      map[string]string
	Dirs      map[string]fs.FS
	GoFiles   map[string][]string
	files     map[fileKey]cachedFile
	scripts   map[fileKey]File
	Inputs    []string
}

// New starts a fresh type universe for source checks, discovery and emission.
func New(build sourcefs.Context) *Index {
	i := &Index{
		Build:     build,
		Sizes:     types.SizesFor("gc", build.GOARCH),
		Positions: token.NewFileSet(),
		Deps:      make(map[string]string),
		Dirs:      make(map[string]fs.FS),
		GoFiles:   make(map[string][]string),
		files:     make(map[fileKey]cachedFile),
	}
	i.Importer = importer.ForCompiler(i.Positions, "gc", func(path string) (io.ReadCloser, error) {
		filename := i.Deps[path]
		if filename == "" {
			return nil, fmt.Errorf("missing export data for %q", path)
		}
		i.Inputs = append(i.Inputs, filename)
		return os.Open(filename)
	})
	return i
}

// Preset indexes local requests together with the package listing a preset.
// Its third-party imports may be absent from the host go.mod, so asking for
// them directly could fail under -mod=readonly.
func (i *Index) Preset(root, listing string, requests []string) ([]string, error) {
	first := []string{listing}
	if mod, err := sourcefs.ReadModule(i.DirFS(root), false); err == nil {
		for _, path := range requests {
			if path == mod.Path || strings.HasPrefix(path, mod.Path+"/") && !strings.Contains(path, "...") {
				first = append(first, path)
			}
		}
	}
	_, imports, err := i.list(root, first, listing)
	return imports, err
}

// Resolve reuses canonical paths indexed by earlier queries. Let go list
// expand patterns and relative paths in the same batch as missing imports.
func (i *Index) Resolve(root string, requests []string) ([]string, error) {
	var known, pending []string
	for _, path := range requests {
		if i.Deps[path] != "" {
			known = append(known, path)
		} else {
			pending = append(pending, path)
		}
	}
	if len(pending) == 0 {
		return known, nil
	}
	paths, _, err := i.list(root, pending, "")
	return append(known, paths...), err
}

// Return requested packages and, for a preset, the listing's direct imports.
// Dependencies supply type information without granting a script import.
func (i *Index) list(root string, imports []string, listing string) (selected, preset []string, err error) {
	// Strip machine paths and disable inlining. The type importer needs no
	// native object code, linker data, or inlined function bodies.
	args := []string{"list", "-mod=readonly", "-trimpath", "-gcflags=all=-l", "-export", "-deps", "-json=ImportPath,Export,Dir,GoFiles,DepOnly,Imports,Module"}
	if i.Overlay != "" {
		args = append(args, "-overlay="+i.Overlay)
	}
	goos, arch := i.Build.GOOS, i.Build.GOARCH
	if tags := i.Build.BuildTags; len(tags) != 0 {
		args = append(args, "-tags="+strings.Join(tags, ","))
	}
	cmd := exec.Command("go", append(args, imports...)...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0")
	// Honor an explicit workspace without picking up an unrelated parent go.work.
	if work := os.Getenv("GOWORK"); work == "" || work == "auto" {
		cmd.Env = append(cmd.Env, "GOWORK=off")
	} else if work != "off" {
		i.Inputs = append(i.Inputs, work)
	}
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("go list for %s/%s: %w", goos, arch, err)
	}
	list := json.NewDecoder(bytes.NewReader(data))
	modules := make(map[string]bool)
	for list.More() {
		var pkg struct {
			ImportPath, Export, Dir string
			GoFiles, Imports        []string
			DepOnly                 bool
			Module                  struct{ GoMod string }
		}
		if err := list.Decode(&pkg); err != nil {
			return nil, nil, fmt.Errorf("decode go list output: %w", err)
		}
		// The resolved module file can live outside root, including for
		// dependencies selected by a workspace or a local replacement.
		if path := pkg.Module.GoMod; path != "" && !modules[path] {
			modules[path] = true
			i.Inputs = append(i.Inputs, path)
		}
		// Re-exported types may have methods in a dependency. Index its
		// sources without granting an import or adding it to the archive.
		if old := i.Deps[pkg.ImportPath]; old != "" && old != pkg.Export {
			return nil, nil, fmt.Errorf("%s: Go export data changed during generation", pkg.ImportPath)
		}
		if pkg.Dir != "" {
			i.Dirs[pkg.ImportPath] = i.DirFS(pkg.Dir)
			i.GoFiles[pkg.ImportPath] = pkg.GoFiles
		}
		i.Deps[pkg.ImportPath] = pkg.Export
		if !pkg.DepOnly {
			// Direct native packages are inputs even when their types come
			// entirely from export data and no source parsing is necessary.
			for _, name := range pkg.GoFiles {
				i.Inputs = append(i.Inputs, filepath.Join(pkg.Dir, name))
			}
			selected = append(selected, pkg.ImportPath)
			if pkg.ImportPath == listing {
				preset = pkg.Imports
			}
		}
	}
	return selected, preset, nil
}

// DirFS records files opened by discovery and emission, including sources
// selected implicitly. Optional inputs which are absent are not recorded.
func (i *Index) DirFS(dir string) fs.FS {
	return inputDir{dir, i}
}

type inputDir struct {
	dir   string
	index *Index
}

func (d inputDir) Open(name string) (fs.File, error) {
	f, err := os.DirFS(d.dir).Open(name)
	if err == nil {
		d.index.Inputs = append(d.index.Inputs, filepath.Join(d.dir, filepath.FromSlash(name)))
	}
	return f, err
}
