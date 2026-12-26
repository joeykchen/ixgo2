package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/xgofront"
)

func testIndex(imp types.Importer) *loader.Index {
	index := loader.New(sourcefs.Context{})
	index.Importer = imp
	return index
}

func (m manifest) generateBindings(imp types.Importer, root fs.FS) ([]byte, error) {
	return m.generateBindingsWithDirs(imp, root, nil)
}

func (m manifest) generateBindingsWithDirs(imp types.Importer, root fs.FS, pkgDirs map[string]fs.FS) ([]byte, error) {
	index := testIndex(imp)
	index.Dirs = pkgDirs
	return newGenerator().generateBindings(m, index, root)
}

func discoverManifest(hostPackage string, imp types.Importer, paths []string, classes map[string][]string, objects bool, diagnostics io.Writer) (manifest, error) {
	m := manifest{Package: hostPackage}
	err := m.discoverPackages(testIndex(imp), paths, classes, objects, diagnostics)
	return m, err
}

// Check the generated Go even on Wasm, where the go command is unavailable.
func checkPackage(t *testing.T, path, src string, imports xgofront.Packages) *types.Package {
	t.Helper()
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "api.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{Importer: imports}).Check(path, fs, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

func wantSource(t *testing.T, src string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(src, fragment) {
			t.Errorf("missing %q in generated source:\n%s", fragment, src)
		}
	}
}

func rejectSource(t *testing.T, src string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if strings.Contains(src, fragment) {
			t.Errorf("unexpected %q in generated source:\n%s", fragment, src)
		}
	}
}

// Type check generated value and record adapters against the VM surface
// they use. This works without a Go toolchain on the target platform.
func checkAdapterSource(t *testing.T, src []byte, imports xgofront.Packages) {
	t.Helper()
	imports[runtimePath] = checkPackage(t, runtimePath, `package runtime
	type Bindings map[string]any
	type SourcePackage map[string]string
	type CallFrame interface {
		Any(int) any
		Int(int) int
		ScalarPointer(int) any
		SetAny(int,any)
		SetBool(int,bool)
		SetInt(int,int)
	}
	func HostFunc[F any](func(CallFrame)) any{return nil}
	func HostHandle[T any]() any{return nil}
	func WatchValue[T any](CallFrame,int) *T{return nil}
	func ValuePointer[T any](CallFrame,int,func(any) T,func(T) any) *T{return nil}
	`, nil)
	checkPackage(t, "example.org/host", string(src), imports)
}

func TestBindings(t *testing.T) {
	// Imports can share a package name, including the frame parameter name.
	source := `package f
		type Key = uint16
		const Rate = 7
		func Read(Key, float32, string, bool, any) float32
		func NotListed()
	`
	imports := xgofront.Packages{}
	m := manifest{Package: "host"}
	for _, path := range []string{"example/api", "example/other"} {
		imports[path] = checkPackage(t, path, source, nil)
		m.Bindings = append(m.Bindings, packageBindings{Path: path, Names: []string{"Read", "Rate"}})
	}
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	if more, err := m.generateBindings(imports, nil); err != nil || !bytes.Equal(src, more) {
		t.Fatalf("inconsistent generation: %v", err)
	}
	wantSource(t, string(src), `"example/api.Read"`, `"example/other.Read"`, "f1.Read(", "f2.Read(", "const Rate = 7")
	rejectSource(t, string(src), "NotListed", "Effect:")
}

func TestRejectedBindings(t *testing.T) {
	pkg := checkPackage(t, "example/api", `package api
		type private int
		func hidden()
		func Bad(private)
		var Global int
		const Rate = 5
		func Work(int) int
	`, nil)
	for _, g := range []packageBindings{
		{}, {Names: []string{"Work", "Work"}}, {Names: []string{"hidden"}},
		{Names: []string{"Missing"}}, {Names: []string{"Bad"}}, {Names: []string{"Global"}},
		{Names: []string{"Work"}, Effects: map[string]string{"Missing": "pure"}},
		{Names: []string{"Work"}, Effects: map[string]string{"Work": ""}},
		{Names: []string{"Rate"}, Effects: map[string]string{"Rate": "pure"}},
	} {
		g.Path = pkg.Path()
		m := manifest{Package: "host", Bindings: []packageBindings{g}}
		if _, err := m.generateBindings(xgofront.Packages{pkg.Path(): pkg}, nil); err == nil {
			t.Errorf("accepted %+v", g)
		}
	}
}

func TestDataTypes(t *testing.T) {
	const path = "example/reflect"
	pkg := checkPackage(t, path, `package reflect
 type ID int
 type Row struct{ N int; S string }
 type List []int
 type Hidden struct{ id int }
 type Nested struct{ N ID }
 type Generic[T any] struct{ V T }
 type Alias = int
 `, nil)
	render := func(keys ...string) ([]byte, error) {
		m := manifest{Package: "bridge", Bindings: []packageBindings{{Path: path, Names: keys}}}
		return m.generateBindings(xgofront.Packages{path: pkg}, nil)
	}
	got, err := render("ID", "Row")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ID", "Row"} {
		if !bytes.Contains(got, []byte("reflect1.TypeFor[reflect."+key+"]()")) {
			t.Fatalf("missing %s binding in %s", key, got)
		}
	}
	for _, key := range []string{"List", "Hidden", "Nested", "Generic", "Alias"} {
		if _, err := render(key); err == nil {
			t.Errorf("accepted %s", key)
		}
	}
}

func TestUnwrapPackageIdentity(t *testing.T) {
	const left, right, front = "left/conv", "right/conv", "example/front"
	imports := xgofront.Packages{
		left:  checkPackage(t, left, "package conv; func Unpack(any) any; func Other()", nil),
		right: checkPackage(t, right, "package conv; func Unpack(any) any", nil),
		front: checkPackage(t, front, "package front; func Receive(any)", nil),
	}
	m := manifest{Package: "host", Bindings: []packageBindings{
		{Path: left, Names: []string{"Unpack"}},
		{Path: left, Names: []string{"Other"}},
		{Path: front, Names: []string{"Receive"}, Unwrap: "conv.Unpack"},
	}}
	// Repeated grants for one package do not make its name ambiguous.
	if _, err := m.generateBindings(imports, nil); err != nil {
		t.Fatal(err)
	}
	m.Bindings = append(m.Bindings, packageBindings{Path: right, Names: []string{"Unpack"}})
	for range 2 {
		if _, err := m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), "ambiguous package \"conv\"") {
			t.Errorf("ambiguous unwrap: %v", err)
		}
		m.Bindings[0], m.Bindings[3] = m.Bindings[3], m.Bindings[0]
	}
	// An inferred helper already carries its framework package's path.
	m.Bindings[2].unwrapPath = left
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), `conv "left/conv"`, "XgoReceive(conv.Unpack(a0))")
}
