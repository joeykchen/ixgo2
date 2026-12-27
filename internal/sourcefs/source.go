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
	m, err := parseModule(data, versioned)
	if err != nil {
		return buildcfg.Module{}, err
	}
	if !validSourcePath(m.Path) {
		return buildcfg.Module{}, fmt.Errorf("missing or invalid module path in go.mod")
	}
	return m, nil
}

func parseModule(data []byte, versioned bool) (buildcfg.Module, error) {
	if !versioned {
		return buildcfg.Module{Path: modfile.ModulePath(data)}, nil
	}
	mod, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return buildcfg.Module{}, err
	}
	var m buildcfg.Module
	if mod.Module != nil {
		m.Path = mod.Module.Mod.Path
	}
	if mod.Go != nil {
		m.GoVersion = "go" + mod.Go.Version
	}
	return m, nil
}

// validSourcePath accepts the slash-separated paths used by module and import names.
func validSourcePath(path string) bool {
	return path != "" && path != "." && fs.ValidPath(path) && !strings.Contains(path, "\\")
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
	if !validSourcePath(rel) {
		return nil, fmt.Errorf("invalid import %q", name)
	}
	nested, err := hasNestedModule(root, rel)
	if err != nil {
		return nil, err
	}
	if nested {
		return nil, nil
	}
	return fs.Sub(root, rel)
}

// hasNestedModule reports whether an import path crosses a child module.
func hasNestedModule(root fs.FS, rel string) (bool, error) {
	// A nested module owns its whole subtree, including directories
	// whose import paths still have this module's prefix.
	prefix := ""
	for part := range strings.SplitSeq(rel, "/") {
		prefix += part
		nested, err := regularModule(root, prefix)
		if err != nil {
			return false, err
		}
		if nested {
			return true, nil
		}
		prefix += "/"
	}
	return false, nil
}

func regularModule(root fs.FS, dir string) (bool, error) {
	info, err := fs.Stat(root, dir+"/go.mod")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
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
		ctx.ToolTags = crossCompileTags(ctx.ToolTags, features)
	}
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = target.GOOS, target.GOARCH, false
	ctx.BuildTags = slices.Clone(tags)
	return Context{ctx}, nil
}

func crossCompileTags(tags []string, features string) []string {
	// Retain compiler experiment tags without enabling the build
	// machine's CPU features in a different target.
	tags = slices.DeleteFunc(slices.Clone(tags), func(tag string) bool {
		return !strings.HasPrefix(tag, "goexperiment.")
	})
	return append(tags, strings.Fields(features)...)
}

type goFileKind uint8

const (
	nonGoFile goFileKind = iota
	goSourceFile
	goTestFile
)

func classifyGoFile(name string) goFileKind {
	if !strings.HasSuffix(name, ".go") {
		return nonGoFile
	}
	if strings.HasSuffix(name, "_test.go") {
		return goTestFile
	}
	return goSourceFile
}

func isGoFile(name string) bool { return classifyGoFile(name) != nonGoFile }

func isTestGoFile(name string) bool { return classifyGoFile(name) == goTestFile }

// IgnoreGo reports whether to skip a .go file before reading its contents.
func IgnoreGo(name string, tests bool) bool {
	kind := classifyGoFile(name)
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || kind == goTestFile && !tests
}

// MatchSource applies target, build tag and cgo rules to Go contents.
// Other eligible sources pass through unchanged.
func (ctx Context) MatchSource(name string, data []byte) (bool, error) {
	kind := classifyGoFile(name)
	if kind == nonGoFile {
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
	if kind == goTestFile {
		return false, fmt.Errorf("use of cgo in test %s not supported", name)
	}
	return false, nil
}

func importsC(name string, data []byte) bool {
	// Avoid a second parse on the common path. "C" may be escaped
	// in a quoted import or contain ignored CR bytes in a raw string.
	if !containsAny(data, []byte(`"C"`), []byte(`"\`), []byte("`C"), []byte("`\r")) {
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

func containsAny(data []byte, needles ...[]byte) bool {
	for _, needle := range needles {
		if bytes.Contains(data, needle) {
			return true
		}
	}
	return false
}

// ReadPackage loads a buildable package, optionally including non-Go sources.
func ReadPackage[T string | []byte](ctx Context, dir fs.FS, extra func(string) bool, tests bool) (map[string]T, error) {
	files, err := ReadDir[T](dir, packageFile(extra, tests), &ctx)
	if err == nil && len(files) == 0 {
		return nil, fmt.Errorf("no buildable files")
	}
	return files, err
}

func packageFile(extra func(string) bool, tests bool) func(string) bool {
	return func(name string) bool {
		if isGoFile(name) {
			return !IgnoreGo(name, tests)
		}
		return extra != nil && extra(name)
	}
}

// ReadDir returns eligible regular files, possibly none. A nil context
// defers Go constraints to the caller's in-memory parser.
func ReadDir[T string | []byte](dir fs.FS, accepts func(string) bool, ctx *Context) (map[string]T, error) {
	if dir == nil {
		return nil, fs.ErrInvalid
	}
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, err
	}
	files := make(map[string]T)
	for _, e := range entries {
		name, data, ok, err := readEntry[T](dir, e, accepts, ctx)
		if err != nil {
			return nil, err
		}
		if ok {
			files[name] = data
		}
	}
	return files, nil
}

func readEntry[T string | []byte](dir fs.FS, entry fs.DirEntry, accepts func(string) bool, ctx *Context) (string, T, bool, error) {
	name := entry.Name()
	var zero T
	if !entry.Type().IsRegular() || !accepts(name) {
		return name, zero, false, nil
	}
	data, ok, err := readSource[T](dir, name, ctx)
	return name, data, ok, err
}

func readSource[T string | []byte](dir fs.FS, name string, ctx *Context) (T, bool, error) {
	data, err := fs.ReadFile(dir, name)
	var zero T
	if err != nil {
		return zero, false, err
	}
	if ctx != nil {
		ok, err := ctx.MatchSource(name, data)
		if err != nil {
			return zero, false, err
		}
		if !ok {
			return zero, false, nil
		}
	}
	return T(data), true, nil
}
