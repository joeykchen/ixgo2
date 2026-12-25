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
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// Index is shared by the sequential discovery passes for one target.
type Index struct {
	types.Importer
	Build     sourcefs.Context
	Sizes     types.Sizes
	Positions *token.FileSet
	Deps      map[string]string
	Dirs      map[string]fs.FS
	GoFiles   map[string][]string
	files     map[fileKey]cachedFile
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
		return os.Open(filename)
	})
	return i
}

// Root distinguishes requested packages from dependencies in the index.
type Root struct {
	ImportPath string
	Imports    []string
}

// List resolves the requested packages together and indexes their dependencies.
// The caller decides which package definitions to publish in the script API.
func (i *Index) List(root string, imports []string) ([]Root, error) {
	if len(imports) == 0 {
		return nil, nil
	}
	// Strip machine paths and disable inlining. The type importer needs no
	// native object code, linker data, or inlined function bodies.
	args := []string{"list", "-mod=readonly", "-trimpath", "-gcflags=all=-l", "-export", "-deps", "-json=ImportPath,Export,Dir,GoFiles,DepOnly,Imports"}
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
	}
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list for %s/%s: %w", goos, arch, err)
	}
	var selected []Root
	list := json.NewDecoder(bytes.NewReader(data))
	for list.More() {
		var pkg struct {
			Root
			Export, Dir string
			GoFiles     []string
			DepOnly     bool
		}
		if err := list.Decode(&pkg); err != nil {
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		// Re-exported types may have methods in a dependency. Index its
		// sources without granting an import or adding it to the archive.
		if old := i.Deps[pkg.ImportPath]; old != "" && old != pkg.Export {
			return nil, fmt.Errorf("%s: Go export data changed during generation", pkg.ImportPath)
		}
		if pkg.Dir != "" {
			i.Dirs[pkg.ImportPath] = os.DirFS(pkg.Dir)
			i.GoFiles[pkg.ImportPath] = pkg.GoFiles
		}
		i.Deps[pkg.ImportPath] = pkg.Export
		if !pkg.DepOnly {
			selected = append(selected, pkg.Root)
		}
	}
	return selected, nil
}
