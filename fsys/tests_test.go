package fsys

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestDriverPaths(t *testing.T) {
	const root = "test.local/root"
	for _, tc := range []struct{ name, pkg, ext string }{
		{"lib", root, ""},
		{"lib_test", "", root + "_test"},
	} {
		files := fstest.MapFS{"file_test.go": source("package " + tc.name)}
		calls := 0
		driver := func(pkg, ext string) (string, error) {
			calls++
			if pkg != tc.pkg || ext != tc.ext {
				t.Fatalf("driver received %q and %q", pkg, ext)
			}
			return "package main", nil
		}
		if _, err := CompileTests(files, nil, compiler.Options{}, driver); err != nil || calls != 1 {
			t.Fatal(err, calls)
		}
		bindings := ixgo2.Bindings{cmp.Or(tc.pkg, tc.ext): ixgo2.SourcePackage{}}
		if _, err := CompileTests(files, bindings, compiler.Options{}, driver); err == nil || calls != 1 {
			t.Fatal("source conflict must stop before the driver", err, calls)
		}
	}
}

func TestTestPackageClassifier(t *testing.T) {
	for _, tc := range []struct {
		name, file, packageName, want string
	}{
		{"internal package", "a.go", "app", "app"},
		{"external package", "a_test.go", "app_test", "app_test"},
		{"test suffix without external package", "a_test.go", "app", "app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testPackageClassifier{path: "app", external: "app_test"}
			if got, err := c.key(tc.file, tc.packageName); err != nil || got != tc.want {
				t.Fatalf("key = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestSortedTestFiles(t *testing.T) {
	names := sortedTestFiles(map[string][]byte{
		"z_test.go": nil,
		"b.go":      nil,
		"a_test.go": nil,
		"a.go":      nil,
	})
	want := []string{"a.go", "b.go", "a_test.go", "z_test.go"}
	if !slices.Equal(names, want) {
		t.Fatalf("sorted files = %v, want %v", names, want)
	}
}

func TestExternalPackage(t *testing.T) {
	files := fstest.MapFS{
		"go.mod": source("module app"),
		"lib.go": source(`package lib
func Result() string{return "root"}`),
		"lib_test.go": source(`//go:build internaltest

package lib
import "app/sub"
import _ "embed"
//go:embed prefix
var inner string
var Log string
func TestInside(){ Log+=inner+Result()+sub.Name }`),
		"a_test.go": source(`package lib_test
import "app"
import _ "embed"
//go:embed label
var label string
func init(){lib.Log=label}
func TestOutside(){lib.Log+="outside"}`),
		"label": source("wrong"),
		"sub/sub.go": source(`//go:build internaltest

package sub
import _ "embed"
//go:embed label
var Name string`),
		"sub/label":       source("sub"),
		"sub/sub_test.go": source("invalid"),
		"omit_test.go":    source("//go:build ignore\n\ninvalid"),
	}
	p, err := Compile(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkResult(t, p, "root")
	opt := compiler.Options{
		BuildTags: []string{"internaltest"},
		Assets:    fstest.MapFS{"label": source("init"), "prefix": source("in")},
	}
	p, err = CompileTests(files, nil, opt, func(pkg, external string) (string, error) {
		opt.BuildTags[0] = "changed" // Dependency selection must match the root.
		if pkg != "app" || external != "app_test" {
			t.Fatal(pkg, external)
		}
		return fmt.Sprintf(`package main
import lib %q
import xtest %q
func Result()string{lib.TestInside();xtest.TestOutside();return lib.Log}`, pkg, external), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkReloadedResult(t, p, "initinrootsuboutside")
}

func TestInvalidTestPackages(t *testing.T) {
	files := fstest.MapFS{"go.mod": source("module app"), "a.go": source("package p")}
	build := func() error { _, err := CompileTests(files, nil, compiler.Options{}, nil); return err }
	for _, invalid := range []string{"broken", "package q", "package q_test", "package p_test;func f(){missing()}"} {
		files["a_test.go"] = source(invalid)
		if err := build(); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	files["a_test.go"] = source("package p_test")
	fail := errors.New("main failed")
	_, err := CompileTests(files, nil, compiler.Options{}, func(string, string) (string, error) { return "", fail })
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	if _, err := CompileTests(files, ixgo2.Bindings{"app": ixgo2.SourcePackage{}}, compiler.Options{}, nil); err == nil {
		t.Fatal("ignored conflicting source package")
	}
	if err := build(); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyTestFiles(t *testing.T) {
	for _, pkg := range []string{"lib", "lib_test", "main"} {
		files := fstest.MapFS{"sample_test.go": source("package " + pkg + `
func TestSample() string {return "ran"}`)}
		p, err := CompileTests(files, nil, compiler.Options{}, func(path, ext string) (string, error) {
			if pkg == "lib_test" {
				path = ext
			}
			return fmt.Sprintf(`package main
import tested %q
func Result()string{return tested.TestSample()}`, path), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		checkResult(t, p, "ran")
		if _, err := Compile(files, nil); err == nil {
			t.Fatal("ordinary build included test files")
		}
	}
}

func TestDefaultDriver(t *testing.T) {
	files := fstest.MapFS{
		"z.go":      source(`package suffix_test;var Value = "init";func main(){panic("wrong entry")}`),
		"a_test.go": source(`package suffix_test;func init(){if Value != "init" { panic("wrong package") }};func TestSample(){panic("must be selected")}`),
	}
	opt := compiler.Options{}.WithInitImports(map[string][]string{"": {"support"}})
	bindings := ixgo2.Bindings{"support": ixgo2.SourcePackage{"lib.go": "package support;func Record();func init(){Record()}"}}
	called := false
	bindings["support.Record"] = func() { called = true }
	p, err := CompileTests(files, bindings, opt, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Call(); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("driver lost the host's initialization dependency")
	}
}
