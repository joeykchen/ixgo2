package fsys

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// TestDriver returns Go source for the entry point. Missing packages have empty paths.
type TestDriver func(pkg, external string) (string, error)

// CompileTests includes tests only at root. Both test packages use opt.Assets
// or root for embeds. A nil driver runs only package initialization.
func CompileTests(root fs.FS, bindings ixgo2.Bindings, opt compiler.Options, driver TestDriver) (*ixgo2.Program, error) {
	if driver == nil {
		driver = func(string, string) (string, error) { return "package main\nfunc main(){}", nil }
	}
	return compile(root, bindings, opt, driver)
}

func testSources(ctx sourcefs.Context, root fs.FS, module string, bindings ixgo2.Bindings, driver TestDriver) (ixgo2.SourcePackage, map[string]ixgo2.SourcePackage, error) {
	files, err := sourcefs.ReadPackage[[]byte](ctx, root, nil, true)
	if err != nil {
		return nil, nil, err
	}
	paths := testPackagePaths(module)
	packages, err := testPackages(files, paths[0], paths[1])
	if err != nil {
		return nil, nil, err
	}
	paths, err = resolveTestPackages(paths, packages, bindings)
	if err != nil {
		return nil, nil, err
	}
	src, err := driver(paths[0], paths[1])
	if err != nil {
		return nil, nil, err
	}
	return ixgo2.SourcePackage{"main.go": src}, packages, nil
}

func testPackagePaths(module string) [2]string {
	if module == "" {
		module = "test.local/root"
	}
	return [2]string{module, module + "_test"}
}

func resolveTestPackages(paths [2]string, packages map[string]ixgo2.SourcePackage, bindings ixgo2.Bindings) ([2]string, error) {
	for i, key := range paths {
		if packages[key] == nil {
			paths[i] = ""
			continue
		}
		if _, ok := bindings[key].(ixgo2.SourcePackage); ok {
			return [2]string{}, fmt.Errorf("test package %q conflicts with source binding", key)
		}
	}
	return paths, nil
}

func testPackages(files map[string][]byte, path, ext string) (map[string]ixgo2.SourcePackage, error) {
	packages := map[string]ixgo2.SourcePackage{}
	fset := token.NewFileSet()
	names := sortedTestFiles(files)
	classifier := testPackageClassifier{path: path, external: ext}
	for _, file := range names {
		tree, err := parser.ParseFile(fset, file, files[file], parser.PackageClauseOnly)
		if err != nil {
			return nil, err
		}
		key, err := classifier.key(file, tree.Name.Name)
		if err != nil {
			return nil, err
		}
		if packages[key] == nil {
			packages[key] = ixgo2.SourcePackage{}
		}
		packages[key][file] = string(files[file])
	}
	return packages, nil
}

func isTestFile(name string) bool { return strings.HasSuffix(name, "_test.go") }

func sortedTestFiles(files map[string][]byte) []string {
	names := slices.Sorted(maps.Keys(files))
	slices.SortStableFunc(names, func(a, b string) int {
		if isTestFile(a) == isTestFile(b) {
			return 0
		}
		if isTestFile(a) {
			return 1
		}
		return -1
	})
	return names
}

type testPackageClassifier struct {
	path     string
	external string
	name     string
}

func (c *testPackageClassifier) key(file, got string) (string, error) {
	test := isTestFile(file)
	if c.name == "" {
		c.name = got
		if test {
			c.name = strings.TrimSuffix(c.name, "_test")
		}
	}
	if test && got == c.name+"_test" {
		return c.external, nil
	}
	if got != c.name {
		return "", fmt.Errorf("%s: package %q conflicts with %q", file, got, c.name)
	}
	return c.path, nil
}
