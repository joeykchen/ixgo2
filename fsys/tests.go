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

func compileDriver(files map[string][]byte, module sourcefs.Module, bindings ixgo2.Bindings, opt compiler.Options, driver TestDriver, local compiler.SourceLoader) (*ixgo2.Program, error) {
	if module.Path == "" {
		module.Path = "test.local/root"
	}
	paths := [2]string{module.Path, module.Path + "_test"}
	packages, err := testPackages(files, paths[0], paths[1])
	if err != nil {
		return nil, err
	}
	// Blank imports compile and initialize even packages omitted by the driver.
	imports := "package main\n"
	for i, key := range paths {
		if packages[key] == nil {
			paths[i] = ""
			continue
		}
		if _, ok := bindings[key].(ixgo2.SourcePackage); ok {
			return nil, fmt.Errorf("test package %q conflicts with source binding", key)
		}
		imports += fmt.Sprintf("import _ %q\n", key)
	}
	src, err := driver(paths[0], paths[1])
	if err != nil {
		return nil, err
	}
	load := func(path string) (ixgo2.SourcePackage, fs.FS, error) {
		if src := packages[path]; src != nil {
			return src, opt.Assets, nil
		}
		if local == nil {
			return nil, nil, nil
		}
		return local(path)
	}
	return opt.WithModule(module.Path, module.GoVersion, load).CompileFiles(ixgo2.SourcePackage{"imports.go": imports, "main.go": src}, bindings)
}

func testPackages(files map[string][]byte, path, ext string) (map[string]ixgo2.SourcePackage, error) {
	packages := map[string]ixgo2.SourcePackage{}
	fset := token.NewFileSet()
	var name string
	// Regular files establish the package name, which may itself end in "_test".
	names := slices.Sorted(maps.Keys(files))
	isTest := func(s string) bool { return strings.HasSuffix(s, "_test.go") }
	for i, file := range names {
		if !isTest(file) {
			names[0], names[i] = file, names[0]
			break
		}
	}
	for _, file := range names {
		tree, err := parser.ParseFile(fset, file, files[file], parser.PackageClauseOnly)
		if err != nil {
			return nil, err
		}
		got := tree.Name.Name
		test := isTest(file)
		if name == "" {
			name = got
			if test {
				name = strings.TrimSuffix(name, "_test")
			}
		}
		key := path
		if test && got == name+"_test" {
			key = ext
		} else if got != name {
			return nil, fmt.Errorf("%s: package %q conflicts with %q", file, got, name)
		}
		if packages[key] == nil {
			packages[key] = ixgo2.SourcePackage{}
		}
		packages[key][file] = string(files[file])
	}
	return packages, nil
}
