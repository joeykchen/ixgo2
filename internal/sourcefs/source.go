// Package sourcefs shares source selection between the Go and XGo loaders.
package sourcefs

import (
	"bytes"
	"errors"
	"fmt"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
)

// ReadModule remains tolerant of unrelated directives in path-only mode.
func ReadModule(root fs.FS, versioned bool) (buildcfg.Module, error) {
	data, err := fs.ReadFile(root, "go.mod")
	if err != nil {
		return buildcfg.Module{}, err
	}
	var m buildcfg.Module
	if versioned {
		mod, err := modfile.ParseLax("go.mod", data, nil)
		if err != nil {
			return buildcfg.Module{}, err
		}
		if mod.Module != nil {
			m.Path = mod.Module.Mod.Path
		}
		if mod.Go != nil {
			m.GoVersion = "go" + mod.Go.Version
		}
	} else {
		m.Path = modfile.ModulePath(data)
	}
	if !fs.ValidPath(m.Path) || m.Path == "." || strings.Contains(m.Path, "\\") {
		return buildcfg.Module{}, fmt.Errorf("missing or invalid module path in go.mod")
	}
	return m, nil
}

// LocalDir recognizes only imports below this module, never sibling paths
// sharing a common prefix. A nil directory asks the regular importer.
func LocalDir(root fs.FS, module, name string) (fs.FS, error) {
	rel, local, err := localImportPath(module, name)
	if err != nil {
		return nil, err
	}
	if !local {
		return nil, nil
	}
	// A nested module owns its whole subtree, including directories
	// whose import paths still have this module's prefix.
	end := 0
	for part := range strings.SplitSeq(rel, "/") {
		end += len(part)
		info, err := fs.Stat(root, rel[:end]+"/go.mod")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err == nil && info.Mode().IsRegular() {
			return nil, nil
		}
		end++ // slash
	}
	return fs.Sub(root, rel)
}

func localImportPath(module, name string) (string, bool, error) {
	if module == "" {
		return "", false, nil
	}
	if name == module {
		return "", true, fmt.Errorf("import cycle through %q", name)
	}
	rel, local := strings.CutPrefix(name, module+"/")
	if !local {
		return "", false, nil
	}
	if !fs.ValidPath(rel) || rel == "." || strings.Contains(rel, "\\") {
		return "", true, fmt.Errorf("invalid import %q", name)
	}
	return rel, true, nil
}

// Tags parses the build tag syntax shared by the command-line tools.
func Tags(list string) []string {
	return strings.Fields(strings.ReplaceAll(list, ",", " "))
}

// Context snapshots source selection for one compilation, including lazy
// imports. The interpreter and its generated bindings do not compile cgo.
type Context struct{ build.Context }

func NewContext(target buildcfg.Target, tags []string) (Context, error) {
	target, features, err := buildcfg.ResolveTarget(target)
	if err != nil {
		return Context{}, err
	}
	ctx := build.Default
	if ctx.GOARCH != target.GOARCH {
		// Retain compiler experiment tags without enabling the build
		// machine's CPU features in a different target.
		ctx.ToolTags = slices.DeleteFunc(slices.Clone(ctx.ToolTags), func(tag string) bool {
			return !strings.HasPrefix(tag, "goexperiment.")
		})
		ctx.ToolTags = append(ctx.ToolTags, strings.Fields(features)...)
	}
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = target.GOOS, target.GOARCH, false
	ctx.BuildTags = slices.Clone(tags)
	return Context{ctx}, nil
}

// IgnoreGo reports whether to skip a .go file before reading its contents.
func IgnoreGo(name string, tests bool) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || !tests && strings.HasSuffix(name, "_test.go")
}

// MatchSource applies target, build tag and cgo rules to Go contents.
// Other eligible sources pass through unchanged.
func (ctx Context) MatchSource(name string, data []byte) (bool, error) {
	if !strings.HasSuffix(name, ".go") {
		return true, nil
	}
	ctx.OpenFile = func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	ok, err := ctx.MatchFile("", name)
	if err != nil || !ok {
		return ok, err
	}
	// MatchFile handles build constraints. Go's package loader also
	// excludes files importing "C" when cgo is disabled.
	if !importsC(name, data) {
		return true, nil
	}
	if strings.HasSuffix(name, "_test.go") {
		return false, fmt.Errorf("use of cgo in test %s not supported", name)
	}
	return false, nil
}

func importsC(name string, data []byte) bool {
	// Avoid a second parse on the common path. "C" may be escaped
	// in a quoted import or contain ignored CR bytes in a raw string.
	if !bytes.Contains(data, []byte(`"C"`)) && !bytes.Contains(data, []byte(`"\`)) &&
		!bytes.Contains(data, []byte("`C")) && !bytes.Contains(data, []byte("`\r")) {
		return false
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ImportsOnly|parser.SkipObjectResolution)
	if err != nil {
		// Leave syntax diagnostics to the ordinary parser.
		return false
	}
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "C" {
			return true
		}
	}
	return false
}

// Read loads a buildable package, optionally including non-Go sources.
func (ctx Context) Read(dir fs.FS, extra func(string) bool, tests bool) (map[string][]byte, error) {
	files, err := ReadDir(dir, func(name string) bool {
		if strings.HasSuffix(name, ".go") {
			return !IgnoreGo(name, tests)
		}
		return extra != nil && extra(name)
	}, &ctx)
	if err == nil && len(files) == 0 {
		return nil, fmt.Errorf("no buildable files")
	}
	return files, err
}

// LoadLocal resolves an import below module and reads its buildable files.
// A nil directory means the import belongs to another loader.
func (ctx Context) LoadLocal(root fs.FS, module, name string, extra func(string) bool) (map[string][]byte, fs.FS, error) {
	dir, err := LocalDir(root, module, name)
	if dir == nil {
		return nil, nil, err
	}
	files, err := ctx.Read(dir, extra, false)
	return files, dir, err
}

// ReadDir returns eligible regular files, possibly none. A nil context
// defers Go constraints to the caller's in-memory parser.
func ReadDir(dir fs.FS, accepts func(string) bool, ctx *Context) (map[string][]byte, error) {
	if dir == nil {
		return nil, fs.ErrInvalid
	}
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte)
	for _, e := range entries {
		data, ok, err := readSelectedFile(dir, e, accepts, ctx)
		if err != nil {
			return nil, err
		}
		if ok {
			files[e.Name()] = data
		}
	}
	return files, nil
}

func readSelectedFile(dir fs.FS, entry fs.DirEntry, accepts func(string) bool, ctx *Context) ([]byte, bool, error) {
	name := entry.Name()
	if !entry.Type().IsRegular() || !accepts(name) {
		return nil, false, nil
	}
	data, err := fs.ReadFile(dir, name)
	if err != nil {
		return nil, false, err
	}
	if ctx != nil {
		ok, err := ctx.MatchSource(name, data)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
	}
	return data, true, nil
}

func Strings(files map[string][]byte) map[string]string {
	sources := make(map[string]string, len(files))
	for name, data := range files {
		sources[name] = string(data)
	}
	return sources
}
