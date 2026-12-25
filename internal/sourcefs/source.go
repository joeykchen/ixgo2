// Package sourcefs shares source selection between the Go and XGo loaders.
package sourcefs

import (
	"bytes"
	"fmt"
	"go/build"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
)

func ModulePath(root fs.FS) (string, error) {
	data, err := fs.ReadFile(root, "go.mod")
	if err != nil {
		return "", err
	}
	name := modfile.ModulePath(data)
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") {
		return "", fmt.Errorf("missing or invalid module path in go.mod")
	}
	return name, nil
}

// LocalDir recognizes only imports below this module, never sibling paths
// sharing a common prefix. A nil directory asks the regular importer.
func LocalDir(root fs.FS, module, name string) (fs.FS, error) {
	if module == "" {
		return nil, nil
	}
	if name == module {
		return nil, fmt.Errorf("import cycle through %q", name)
	}
	rel, local := strings.CutPrefix(name, module+"/")
	if !local {
		return nil, nil
	}
	if !fs.ValidPath(rel) || rel == "." || strings.Contains(rel, "\\") {
		return nil, fmt.Errorf("invalid import %q", name)
	}
	return fs.Sub(root, rel)
}

// Read selects a single directory. Go build constraints and the parser
// must see the same bytes, even if the underlying filesystem changes.
func Read(dir fs.FS, extra func(string) bool, tags []string) (map[string][]byte, error) {
	return read(dir, extra, false, tags, Target{})
}

// ReadGo selects Go sources with additional build tags, optionally including tests.
func ReadGo(dir fs.FS, tags []string, tests bool, target Target) (map[string][]byte, error) {
	return read(dir, nil, tests, tags, target)
}

func read(dir fs.FS, extra func(string) bool, tests bool, tags []string, target Target) (map[string][]byte, error) {
	target, err := target.Resolve()
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte)
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = target.GOOS, target.GOARCH, false
	ctx.BuildTags = slices.Concat(ctx.BuildTags, tags)
	ctx.OpenFile = func(file string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(files[file])), nil }
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() {
			continue
		}
		goFile := path.Ext(name) == ".go"
		if goFile {
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || !tests && strings.HasSuffix(name, "_test.go") {
				continue
			}
		} else if extra == nil || !extra(name) {
			continue
		}
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		files[name] = data
		if goFile {
			ok, err := ctx.MatchFile("", name)
			if err != nil {
				return nil, err
			}
			if !ok {
				delete(files, name)
			}
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no buildable files")
	}
	return files, nil
}

func Strings(files map[string][]byte) map[string]string {
	sources := make(map[string]string, len(files))
	for name, data := range files {
		sources[name] = string(data)
	}
	return sources
}
