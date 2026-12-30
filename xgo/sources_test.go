package xgo_test

import (
	"go/constant"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestSourcePackagePrecedence(t *testing.T) {
	const path = "test.org/lib"
	const script = `import "test.org/lib"
func Run() int { var v [lib.X]int; return 10*lib.X+len(v) }`
	files := map[string][]byte{"main.xgo": []byte(script)}
	old := fstest.MapFS{"lib.go": {Data: []byte("package lib; const X=1")}}
	lib := ixgo2.SourcePackage{"lib.go": "package lib; const X=2"}
	h := xgo.Host{
		Bindings: ixgo2.Bindings{path: lib},
		Frontend: xgofront.Config{SourceDirs: map[string]fs.FS{path: old}},
	}
	check := func(p *ixgo2.Program, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		q, err := h.LoadBytecode(ixgotest.Marshal(t, p))
		if err != nil {
			t.Fatal(err)
		}
		for _, program := range []*ixgo2.Program{p, q} {
			f, err := ixgotest.New(t, program).Bind("Run")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := f.Call(); err != nil || got.Int() != 22 {
				t.Fatalf("Run = %v, %v; want 22", got, err)
			}
		}
	}
	check(h.Compile(files))
	cfg, err := h.FrontendConfig()
	if err != nil {
		t.Fatal(err)
	}
	tree, err := cfg.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	check(h.CompileAST(tree))
	stale, err := h.Frontend.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	checkConflict := func(src *xgofront.Source) {
		t.Helper()
		if _, err := h.CompileAST(src); err == nil || !strings.Contains(err.Error(), path) ||
			!strings.Contains(err.Error(), "SourcePackage") || !strings.Contains(err.Error(), "lib.go") {
			t.Fatalf("source conflict: %v", err)
		}
	}
	checkConflict(stale)
	for _, empty := range []ixgo2.SourcePackage{nil, {}} {
		h.Bindings[path] = empty
		if _, err := cfg.AST(files); err == nil || !strings.Contains(err.Error(), "no Go files") {
			t.Errorf("empty SourcePackage fell back to source directory: %v", err)
		}
	}
	h.Bindings[path] = lib
	h.Frontend.SourceDirs = nil
	check(h.Compile(files))
	root := fstest.MapFS{
		"main.xgo":   {Data: files["main.xgo"]},
		"go.mod":     {Data: []byte("module test.org")},
		"lib/lib.go": {Data: []byte("invalid")},
	}
	check(h.CompileFS(root))
	lib["lib.go"] = "package lib; const X=3"
	checkConflict(tree)
}

func TestSourcePackageLayers(t *testing.T) {
	const path = "test.org/lib"
	root := fstest.MapFS{
		"go.mod": {Data: []byte("module test.org")},
		"main.xgo": {Data: []byte(`import "test.org/helper"
if helper.Value() != 22 { panic("inconsistent package") }`)},
		"helper/helper.xgo": {Data: []byte(`package helper
import "test.org/lib"
func Value() int { var v [lib.X]lib.Item; return 10*lib.Initial+len(v) }`)},
		"lib/lib.go":  {Data: []byte("package lib; const Base = 0")},
		"base/on.go":  {Data: []byte("//go:build active\n\npackage base; const N=1")},
		"base/off.go": {Data: []byte("//go:build !active\n\npackage base; const N=0")},
	}
	h := xgo.Host{Bindings: ixgo2.Bindings{
		path: ixgo2.SourcePackage{"explicit.go": `//go:build ignore

package lib
import "test.org/base"
type Item = int
const Base = base.N`},
	}}
	h.Options.BuildTags = []string{"active"}
	h.Options.Patches = map[string]ixgo2.SourcePackage{path: {"patch.go": `package lib
import original "test.org/lib"
const X = original.Base+1
var Initial int
func init() { Initial = X }`}}
	checkMain(t)(h.CompileFS(root))
	cfg, err := h.FrontendConfig()
	if err != nil {
		t.Fatal(err)
	}
	src, err := cfg.ASTFS(root)
	if err != nil {
		t.Fatal(err)
	}
	delete(h.Options.Patches, path)
	if _, err := h.CompileAST(src); err == nil || !strings.Contains(err.Error(), "patch") {
		t.Fatalf("missing patch conflict: %v", err)
	}
}

func TestSourcePackageAPI(t *testing.T) {
	const path = "test.org/api"
	const script = `import "test.org/api"
var v [api.X]int
if len(v) != api.X { panic("inconsistent package") }`
	const api = `package api
const X = 2
type T int
type Alias = int
func (T) Double() T
func Add(n T) T`
	const impl = `package api
const X = 2
type T int
type Alias = int
func (n T) Double() T { return n+n }
func Add(value T) T { return helper(value) }
func helper(value T) T { return value + 1 }`
	files := map[string][]byte{"main.xgo": []byte(script)}
	var h xgo.Host
	bound := ixgo2.SourcePackage{"api.go": impl}
	if err := h.RegisterExtensions(staticExtension(path, api, ixgo2.Bindings{path: bound})); err != nil {
		t.Fatal(err)
	}
	checkMain(t)(h.Compile(files))
	for _, tc := range []struct{ before, after string }{
		{"X = 2", "X = 1"},
		{"X = 2", "X = true"},
		{"Alias = int", "Alias = string"},
		{"T int", "T int32"},
		{"Double() T", "Twice() T"},
		{"Add(value T) T", "Add(value T) any"},
	} {
		bound["api.go"] = strings.Replace(impl, tc.before, tc.after, 1)
		if _, err := h.Compile(files); err == nil || !strings.Contains(err.Error(), path) ||
			!strings.Contains(err.Error(), "declaration") || !strings.Contains(err.Error(), "SourcePackage") {
			t.Errorf("%s: %v", tc.after, err)
		}
	}
}

type sourceDeclarationCase struct {
	name, declaration, implementation string
	accept                            bool
}

func checkSourceDeclarations(t *testing.T, cases []sourceDeclarationCase) {
	t.Helper()
	const path = "test.org/api"
	const prefix = "package api; const X=2; "
	// Import only X so that no instantiation in the script can hide a conflict.
	files := map[string][]byte{"main.xgo": []byte("import \"test.org/api\"\nfunc Run() int { return api.X }")}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var h xgo.Host
			h.AddPackage(path, prefix+tc.declaration, ixgo2.Bindings{path: ixgo2.SourcePackage{"api.go": prefix + tc.implementation}})
			_, err := h.Compile(files)
			if (err == nil) != tc.accept || err != nil && !strings.Contains(err.Error(), "conflicts with SourcePackage") {
				t.Fatalf("accept=%t, got %v", tc.accept, err)
			}
		})
	}
}

func TestImportedDeclarationTypes(t *testing.T) {
	const path = "test.org/api"
	const dep = "test.org/widgets/v2"
	const header = `package api; import w "test.org/widgets/v2"; const X=1
type Box[T any] struct{ Item w.Item; ID _widgets; Value T }
`
	// Compile the declaration and implementation in independent import graphs.
	lower := func(body string) *xgofront.Source {
		t.Helper()
		sources := map[string]map[string]string{
			path: {"api.go": header + body},
			dep:  {"widget.go": "package widgets; type Item int"},
		}
		cfg := xgofront.Config{GoSources: func(path string) (map[string]string, map[string]string) {
			return sources[path], nil
		}}
		src, err := cfg.AST(map[string][]byte{"main.xgo": []byte("import \"test.org/api\"\nfunc Run() int { return api.X }")})
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	decl := lower("type _widgets int; func F(x w.Item, id _widgets) w.Item")
	pkg, err := decl.Imports.Import(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"int", "string"} {
		src := lower("type _widgets " + typ + "; func F(item w.Item, id _widgets) w.Item { return item }")
		src.Declarations = xgofront.Packages{path: pkg}
		_, err := (xgo.Host{}).CompileAST(src)
		if (err == nil) != (typ == "int") || err != nil && !strings.Contains(err.Error(), "conflicts with SourcePackage") {
			t.Errorf("private type %s: %v", typ, err)
		}
	}
}

func TestSourcePackageDeclarationScope(t *testing.T) {
	const hidden = "type id int; func F(id) id"
	const nested = "type id int; type node struct{ Next *node; Value id }; var Root *node"
	const record = "type id int; type S struct{ V id `json:\"v\"` }"
	const constraint = "type id int; type Box[T interface{ Read() struct{ V id `json:\"v\"` } }] []T"
	checkSourceDeclarations(t, []sourceDeclarationCase{
		{"ordinary shadow", "type ID int", "type int = string; type ID int", false},
		{"generic shadow", "type Box[T any] struct{ V int }", "type int = string; type Box[T any] struct{ V int }", false},
		{"variable shadow", "var V int", "type int = string; var V int", false},
		{"function shadow", "func F(int) int", "type int = string; func F(v int) int {return v}", false},
		{"API shadow", "type int string; func F(int) int", "func F(v int) int {return v}", false},
		{"private argument", hidden, "type id string; func F(v id) id { return v }", false},
		{"recursive", nested, nested, true},
		{"ordinary tags", record, strings.Replace(record, "json", "xml", 1), true},
		{"constraint tags", constraint, strings.Replace(constraint, "json", "xml", 1), false},
		{"private field", nested, strings.Replace(nested, "id int", "id string", 1), false},
		{"private term", "type id int; type Box[T id] []T", "type id string; type Box[U id] []U", false},
		{"private constraint", "type c interface{~int}; type Box[T interface{c}] []T", "type c interface{~string}; type Box[U interface{c}] []U", false},
		{"unused private", "type id int", "type id string", true},
		{"absent private alias", "type id = int; type S string; func F(id) S", `type S string; func F(int) S { return "" }`, true},
		{"absent private", "type id int", "", true},
	})
}

func TestGenericSourcePackageAPI(t *testing.T) {
	const box = "type Box[T any] struct{ Value T }"
	const ints = "type Box[T ~int] struct{ Value T }"
	const pair = "type Box[T any, S ~[]T] struct{ Value S }"
	const method = box + "; func (*Box[A]) Get() A"
	const local = "type ID int; type Box[T ID, S ~[]T] struct{ Value S }"
	const alias = "type Box[T any] = []T"
	const shadow = "type id int; type Box[id any] struct{ Value id; Next *Box[id] }"
	checkSourceDeclarations(t, []sourceDeclarationCase{
		{"parameter shadows local", shadow, "type id string; type Box[U any] struct{ Value U; Next *Box[U] }", true},
		{"field name only", "type id int; type Box[T any] struct{ id *Box[T] }", "type Box[U any] struct{ id *Box[U] }", true},
		{"rename", box, "type Box[U any] struct{ Value U }", true},
		{"narrow", box, ints, false},
		{"widen", ints, box, false},
		{"arity", box, "type Box[T, U any] struct{ Value T }", false},
		{"dependent", pair, "type Box[A any, B ~[]A] struct{ Value B }", true},
		{"dependency changed", pair, "type Box[T any, S ~[]int] struct{ Value S }", false},
		{"receiver", method, box + "; func (b *Box[B]) Get() B { return b.Value }", true},
		{"receiver result", box + "; func (Box[A]) Set(v A) Box[A]", box + "; func (Box[B]) Set(arg B) Box[B] { return Box[B]{arg} }", true},
		{"method changed", method, box + "; func (b *Box[B]) Get() int { return 1 }", false},
		{"local type", local, "type ID int; type Box[U ID, V ~[]U] struct{ Value V }", true},
		{"local changed", local, "type ID int; type Box[T ID, S ~[]ID] struct{ Value S }", false},
		{"local union", "type ID int; type Box[T ID | string] []T", "type ID int; type Box[U string | ID] []U", true},
		{"swapped dependency", "type Box[T, U any, S ~[]T] []S", "type Box[U, T any, S ~[]T] []S", false},
		{"alias", alias, "type Box[U any] = []U", true},
		{"alias constraint", alias, "type Box[T ~int] = []T", false},
		{"function", box + "; func Wrap[T any](v T) Box[T] { panic(0) }", box + "; func Wrap[U any](arg U) Box[U] { return Box[U]{arg} }", true},
		{"function constraint", "func F[T any](T) {}", "func F[T ~int](T) {}", false},
	})
}

func TestArchiveSourceConstant(t *testing.T) {
	const path = "github.com/joeykchen/ixgo2/examples/autobind/ledger"
	api, err := os.ReadFile("../examples/autobind/api.zip")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"main.xgo": []byte(`import "` + path + `"
	func Run() int {var rates [ledger.HourlyRate]int;return len(rates)+10*ledger.HourlyRate}`)}
	lib := ixgo2.SourcePackage{"ledger.go": "package ledger;const HourlyRate=7"}
	h := xgo.Host{Frontend: xgofront.Config{API: api}, Bindings: ixgo2.Bindings{path: lib}}
	h = h.WithLifecycle(xgo.ClassLifecycle{}) // Reuse the archive across changing implementations.
	p, err := h.Compile(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings)} {
		if v := ixgotest.Run(t, program, "Run"); v.Int() != 77 {
			t.Fatal(v)
		}
	}
	for _, decl := range []string{"const HourlyRate=8", "const HourlyRate=true", "var HourlyRate=7", "const HourlyRate int32=7"} {
		lib["ledger.go"] = "package ledger;" + decl
		if _, err := h.Compile(files); err == nil || !strings.Contains(err.Error(), "HourlyRate") || !strings.Contains(err.Error(), path) {
			t.Fatalf("%s: %v", decl, err)
		}
	}
	lib["ledger.go"] = "package ledger"
	h.Options.Patches = map[string]ixgo2.SourcePackage{path: {"patch.go": "package ledger;const HourlyRate=8"}}
	if _, err := h.Compile(files); err == nil || !strings.Contains(err.Error(), "HourlyRate") {
		t.Fatal("patch", err)
	}
	h.Options.Patches[path]["patch.go"] = "package ledger;const HourlyRate=7"
	checked := false
	h.Options.CheckSource = func(pkg *types.Package) error { checked = checked || pkg.Path() == path; return nil }
	if _, err := h.Compile(files); err != nil || !checked {
		t.Fatal("valid patch", err)
	}
}

func ratesConfig(path string) xgofront.Config {
	pkg := types.NewPackage(path, "rates")
	pkg.Scope().Insert(types.NewConst(token.NoPos, pkg, "Hourly", types.Typ[types.Int], constant.MakeInt64(7)))
	pkg.MarkComplete()
	return xgofront.Config{Importer: xgofront.Packages{path: pkg}}
}

func TestFoldedImportValidation(t *testing.T) {
	const path = "example.test/rates"
	cfg := ratesConfig(path)
	files := map[string][]byte{"main.xgo": []byte(`import r "example.test/rates"
	func Run() int {var v [r.Hourly]int;return len(v)}`)}
	tree, err := cfg.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.File.Imports) != 0 {
		t.Fatal("expected a fully folded import")
	}
	// A host that supplies only type information needs no source package.
	if _, err := (xgo.Host{}).CompileAST(tree); err != nil {
		t.Fatal(err)
	}
	lib := ixgo2.SourcePackage{"rates.go": "package rates;const Hourly int=8"}
	h := xgo.Host{Frontend: cfg, Bindings: ixgo2.Bindings{path: lib}}
	if _, err := h.CompileAST(tree); err == nil || !strings.Contains(err.Error(), "Hourly") {
		t.Fatal(err)
	}
	root := fstest.MapFS{
		"go.mod":           {Data: []byte("module app.test")},
		"main.xgo":         {Data: []byte("import \"app.test/helper\"\nfunc Run() int{return helper.Run()}")},
		"helper/value.xgo": {Data: append([]byte("package helper\n"), files["main.xgo"]...)},
	}
	if _, err := h.CompileFS(root); err == nil || !strings.Contains(err.Error(), "Hourly") {
		t.Fatal("transitive fold", err)
	}
	// Generator literal bindings deliberately erase native types.
	lib["rates.go"] = "package rates;const Hourly=7"
	p, err := h.CompileAST(tree)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.File.Imports) != 0 || ixgotest.Run(t, p, "Run").Int() != 7 {
		t.Fatal("changed reusable AST")
	}
}

// The helper sorts before rates, so only its original import edge orders
// initialization when XGo turns the last selector into an array length.
func TestFoldedImportOrder(t *testing.T) {
	const path = "example.test/rates"
	const rates = `package rates
import "app.test/trace"
const Hourly = 7
func init() {trace.Add(1)}`
	root := fstest.MapFS{
		"go.mod": {Data: []byte("module app.test")},
		"main.xgo": {Data: []byte(`import "app.test/helper"
func Run() int {return helper.Run()}`)},
		"trace/trace.go": {Data: []byte(`package trace
var Log int
func Add(n int) { Log = 10*Log + n }`)},
		"rates/rates.go": {Data: []byte(rates)},
	}
	check := func(h xgo.Host, name string) {
		t.Helper()
		root["helper/worker.xgo"] = &fstest.MapFile{Data: []byte(`package helper
import "app.test/trace"
import r "` + name + `"
func init() {trace.Add(2)}
func Run() int {var v [r.Hourly]int;return trace.Log*10+len(v)}`)}
		p, err := h.CompileFS(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings)} {
			if got := ixgotest.Run(t, q, "Run").Int(); got != 127 {
				t.Errorf("%s: got %d, want 127", name, got)
			}
		}
	}
	check(xgo.Host{}, "app.test/rates")
	lib := ixgo2.SourcePackage{"rates.go": rates}
	check(xgo.Host{Frontend: ratesConfig(path), Bindings: ixgo2.Bindings{path: lib}}, path)
	h := xgo.Host{Frontend: ratesConfig(path)}
	h.Options.ImportSource = func(name string) (ixgo2.SourcePackage, fs.FS, error) {
		if name == path {
			return lib, nil, nil
		}
		return nil, nil, nil
	}
	check(h, path)
}

func TestFoldedImportPath(t *testing.T) {
	const path = "github.com/goplus/xgo/rates"
	h := xgo.Host{Frontend: ratesConfig(path)}
	h.Options.ImportSource = func(name string) (ixgo2.SourcePackage, fs.FS, error) {
		if name != path {
			t.Fatalf("unexpected import %q", name)
		}
		return ixgo2.SourcePackage{"rates.go": "package rates;const Hourly = 8"}, nil, nil
	}
	for _, src := range []string{`import r "xgo/rates"
var v [r.Hourly]int`, `import "gop/rates"
var v [rates.Hourly]int`} {
		if _, err := h.Compile(map[string][]byte{"main.xgo": []byte(src)}); err == nil || !strings.Contains(err.Error(), "Hourly") {
			t.Errorf("missing conflict for %s: %v", src, err)
		}
	}
}

func TestFrontendPatchRequiresHostConfiguration(t *testing.T) {
	const path = "test.org/lib"
	base := map[string]string{"lib.go": "package lib; const N = 41"}
	patch := ixgo2.SourcePackage{"patch.go": "package lib; func Answer() int { return N+1 }"}
	c := xgofront.Config{GoSources: func(name string) (map[string]string, map[string]string) {
		if name == path {
			return base, patch
		}
		return nil, nil
	}}
	src, err := c.AST(map[string][]byte{"main.xgo": []byte(`import "test.org/lib"
func Run() int { return lib.Answer() }`)})
	if err != nil {
		t.Fatal(err)
	}
	var h xgo.Host
	checkConflict := func() {
		t.Helper()
		if _, err := h.CompileAST(src); err == nil || !strings.Contains(err.Error(), "Host.Options.Patches") {
			t.Fatalf("expected explicit patch configuration diagnostic, got %v", err)
		}
	}
	checkConflict()
	h.Options.Patches = map[string]ixgo2.SourcePackage{path: patch}
	delete(base, "lib.go")
	p, err := h.CompileAST(src)
	if err != nil {
		t.Fatal(err)
	}
	q, err := h.LoadBytecode(ixgotest.Marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*ixgo2.Program{p, q} {
		if got := ixgotest.Run(t, program, "Run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
	patch["patch.go"] = "package lib; func Answer() int { return N }"
	checkConflict()
}
