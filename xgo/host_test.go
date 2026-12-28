package xgo_test

import (
	"bytes"
	"fmt"
	"go/types"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func ExampleRun() {
	_, err := xgo.Run("report 6*7", map[string]any{
		"report": func(n int) { fmt.Println(n) },
	})
	if err != nil {
		panic(err)
	}
	// Output: 42
}

func TestSingleScript(t *testing.T) {
	var values []int
	p, err := xgo.Compile("var n int\nn++\nreport n", ixgo2.Bindings{
		"report": func(n int) { values = append(values, n) },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if code, err := p.RunMain(); code != 0 || err != nil {
			t.Fatal(code, err)
		}
	}
	if !slices.Equal(values, []int{1, 1}) {
		t.Fatal(values)
	}
	if code, err := xgo.Run("report 6*7", nil); code != 2 || err == nil || !strings.Contains(err.Error(), "main.xgo") {
		t.Fatal(code, err)
	}
	if code, err := xgo.Run("panic \"stop\"", nil); code != 2 || err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatal(code, err)
	}
}

func ExampleHost() {
	host := xgo.Host{Bindings: ixgo2.Bindings{
		"report": func(n int) { fmt.Println(n) },
	}}
	if _, err := host.Run(map[string][]byte{"main.xgo": []byte("report 6*7")}); err != nil {
		panic(err)
	}
	// Output: 42
}

func TestRunProject(t *testing.T) {
	h := xgo.Host{}
	dir := fstest.MapFS{
		"go.mod":   {Data: []byte("module demo.test/app\n")},
		"lib/n.go": {Data: []byte("package lib; const N = 42")},
		"main.xgo": {Data: []byte("import \"demo.test/app/lib\"\nif lib.N != 42 { panic(1) }")},
	}
	if code, err := h.RunFS(dir); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	if code, err := h.Run(map[string][]byte{"main.xgo": []byte("unknown()")}); code != 2 || err == nil {
		t.Fatal(code, err)
	}
}

// Pass the result of any Host.Compile variant directly to the check.
func checkMain(t *testing.T) func(*ixgo2.Program, error) {
	return func(p *ixgo2.Program, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		run(t, p)
	}
}

func run(t *testing.T, p *ixgo2.Program) {
	t.Helper()
	i := ixgotest.New(t, p)
	if code, err := i.RunMain(); err != nil || code != 0 {
		t.Fatal(code, err)
	}
}

func TestFunctionsAndReload(t *testing.T) {
	var got int
	h := xgo.Host{Bindings: ixgo2.Bindings{
		"record": func(n int) { got = n },
		"twice":  ixgo2.HostFunc[func(int) int](func(f ixgo2.CallFrame) { f.SetInt(0, 2*f.Int(0)) }),
		"call":   func(cb func() int) int { return cb() },
	}}
	files := map[string][]byte{"main.xgo": []byte("record call(func() int {return twice(21)})")}
	p, err := h.Compile(files)
	if err != nil {
		t.Fatal(err)
	}
	if got != 0 {
		t.Fatal("executed at compile time")
	}
	image := ixgotest.Marshal(t, p)
	h.Bindings["record"] = func(n int) { got = n + 1 }
	q, err := h.LoadBytecode(image)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	if got != 42 {
		t.Fatal(got)
	}
	run(t, q)
	if got != 43 {
		t.Fatal(got)
	}
	if _, err := (xgo.Host{}).Compile(files); err == nil {
		t.Fatal("binding leaked")
	}
}

func TestCompileFS(t *testing.T) {
	root := fstest.MapFS{
		"main.xgo":         {Data: []byte("import \"test.org/app/helper\"\necho helper.Scale(21)")},
		"go.mod":           {Data: []byte("module test.org/app")},
		"helper/lib.xgo":   {Data: []byte("package helper\nimport \"test.org/lib\"\nfunc Scale(n int) int{return lib.Double(n)}")},
		"unused/broken.go": {Data: []byte("bad")},
	}
	const path = "test.org/lib"
	lib := fstest.MapFS{"lib.go": {Data: []byte("package lib;func Double(n int) int{return n*2}")}}
	var out bytes.Buffer
	h := xgo.Host{Frontend: xgofront.Config{SourceDirs: map[string]fs.FS{path: lib}}, Bindings: ixgo2.PrintBindings(&out)}
	h.Options.ImportSource = func(name string) (ixgo2.SourcePackage, fs.FS, error) {
		if name != "fmt" {
			t.Fatalf("unexpected import %q", name)
		}
		return nil, nil, nil
	}
	p, err := h.CompileFS(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.Bindings[path]; ok {
		t.Fatal("mutated bindings")
	}
	run(t, p)
	h.Bindings[path] = ixgo2.SourcePackage{"lib.go": "package lib;func Double(n int) int{return n*3}"}
	p, err = h.CompileFS(root)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	if out.String() != "42\n63\n" {
		t.Fatal(out.String())
	}
	root["go.mod"].Data = []byte("invalid")
	if _, err := h.CompileFS(root); err == nil {
		t.Fatal("invalid module ignored")
	}
}

func TestMixedImport(t *testing.T) {
	root := fstest.MapFS{
		"go.mod": {Data: []byte("module app.test")},
		"main.xgo": {Data: []byte(`import "app.test/lib"
echo lib.Result(), lib.Order`)},
		"lib/generated.go": {Data: []byte(`//go:build active

package lib
type Value int
var Order int
func Result() int { return Value(21).Double() }`)},
		"lib/z.go": {Data: []byte(`//go:build active

package lib
func twice(n int) int { return n*2 }
func init() { Order = Order*10 + 1 }`)},
		"lib/xgo_autogen.go": {Data: []byte(`//go:build !active

package lib
const Order = 0
func Result() int { return 7 }`)},
		"lib/a.xgo": {Data: []byte(`package lib
func (v Value) Double() int { return twice(int(v)) }
func init() { Order = Order*10 + 2 }`)},
	}
	var out bytes.Buffer
	h := xgo.Host{Bindings: ixgo2.PrintBindings(&out)}
	h.Options.BuildTags = []string{"active"}
	p, err := h.CompileFS(root)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	image := ixgotest.Marshal(t, p)
	h.Options.BuildTags = nil
	q, err := h.CompileFS(root)
	if err != nil {
		t.Fatal(err)
	}
	run(t, q)
	cached, err := h.LoadBytecode(image)
	if err != nil {
		t.Fatal(err)
	}
	run(t, cached)
	if got := out.String(); got != "42 12\n7 0\n42 12\n" {
		t.Fatal(got)
	}
}

func TestDeclarations(t *testing.T) {
	var out bytes.Buffer
	b := ixgo2.PrintBindings(&out)
	b["record"] = ixgo2.Procedure{Signature: reflect.TypeFor[func(string)](), Invoke: func(args ...any) { fmt.Fprint(&out, args...) }}
	b["twice"] = func(n int) int { return 2 * n }
	b["pause"] = ixgo2.Yield{}
	b["n"] = new(int)
	b["proxy"] = ixgo2.DirectFunc(nil)
	b["example.test/api.Symbol"] = func(int) {}
	decls, err := compiler.FuncSignatures(b)
	if err != nil || len(decls) != 3 || decls["pause"].Params().Len() != 0 {
		t.Fatal(decls, err)
	}
	explicit := map[string]*types.Signature{"twice": decls["twice"]}
	h := xgo.Host{Bindings: b, Frontend: xgofront.Config{Builtins: explicit}}
	delete(b, "proxy")
	files := map[string][]byte{"main.xgo": []byte("record \"value=\"\necho twice(21)")}
	p, err := h.Compile(files)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	if len(explicit) != 1 || out.String() != "value=42\n" {
		t.Fatal(explicit, out.String())
	}
	explicit["twice"] = decls["record"]
	if _, err := h.Compile(files); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatal(err)
	}
	b["twice"] = (func(int) int)(nil)
	if _, err := h.Compile(files); err == nil || !strings.Contains(err.Error(), "nil host function") {
		t.Fatal(err)
	}
}

func TestSourceOverride(t *testing.T) {
	var out bytes.Buffer
	h := xgo.Host{Bindings: ixgo2.PrintBindings(&out)}
	h.Bindings["twice"] = func(n int) int { return n * 2 }
	p, err := h.Compile(map[string][]byte{"main.xgo": []byte("func twice(n int) int {return 1}\necho twice(21)")})
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	if out.String() != "42\n" {
		t.Fatal(out.String())
	}
}

func TestPackageScopes(t *testing.T) {
	b := ixgo2.Bindings{"scale": func(n int) int { return n * 2 }}
	h := xgo.Host{Bindings: b}
	root := fstest.MapFS{
		"go.mod":    {Data: []byte("module test.org/app")},
		"main.xgo":  {Data: []byte("import \"test.org/app/lib\"\nlib.Run()")},
		"lib/a.xgo": {Data: []byte("package lib\nfunc Run() int {return scale(21)}")},
	}
	if _, err := h.CompileFS(root); err == nil || !strings.Contains(err.Error(), "scale") {
		t.Fatal(err)
	}
	root["lib/b.xgo"] = &fstest.MapFile{Data: []byte("package lib\nfunc scale(n int) int {return n*3}")}
	root["main.xgo"].Data = []byte("import \"test.org/app/lib\"\ntype item struct{}\nfunc (item) scale() int {return 1}\nif lib.Run()+scale(1)!=65 {panic(1)}")
	p, err := h.CompileFS(root)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
}

func TestDependencyAssets(t *testing.T) {
	const path = "demo.test/app/lib"
	root := fstest.MapFS{
		"go.mod":       {Data: []byte("module demo.test/app")},
		"main.xgo":     {Data: []byte("import \"demo.test/app/lib\"\nrecord lib.Value")},
		"note.txt":     {Data: []byte("root")},
		"lib/note.txt": {Data: []byte("local")},
		"lib/lib.go":   {Data: []byte("package lib\nimport _ \"embed\"\n//go:embed note.txt\nvar Value string")},
	}
	var got string
	h := xgo.Host{Bindings: ixgo2.Bindings{"record": func(s string) { got = s }}}
	check := func(want string) {
		t.Helper()
		p, err := h.CompileFS(root)
		if err != nil {
			t.Fatal(err)
		}
		run(t, p)
		if got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	check("local")
	h.Frontend.SourceDirs = map[string]fs.FS{path: fstest.MapFS{"lib.go": root["lib/lib.go"], "note.txt": {Data: []byte("override")}}}
	check("override")
}

func TestEntryAssets(t *testing.T) {
	root := fstest.MapFS{
		"main.xgo": {Data: []byte(`import _ "embed"
//go:embed note.txt
var first string
var (
	//go:embed other.txt
	second string
	third = "!"
)
record first+second+third`)},
		"note.txt":  {Data: []byte("one")},
		"other.txt": {Data: []byte("two")},
	}
	var got string
	h := xgo.Host{Bindings: ixgo2.Bindings{"record": func(s string) { got = s }}}
	for range 2 {
		p, err := h.CompileFS(root)
		if err != nil {
			t.Fatal(err)
		}
		got = ""
		run(t, p)
		if got != "onetwo!" {
			t.Fatalf("unexpected entry assets %q", got)
		}
		root["go.mod"] = &fstest.MapFile{Data: []byte("module demo.test/app")}
	}
}

func TestPackageConflictsConflict(t *testing.T) {
	const path = "test.org/ext"
	for _, tc := range []struct {
		name string
		host xgo.Host
		want string
	}{
		{"declaration", xgo.Host{Frontend: xgofront.Config{Declarations: map[string]string{path: ""}}}, path},
		{"directory", xgo.Host{Frontend: xgofront.Config{SourceDirs: map[string]fs.FS{path: fstest.MapFS{}}}}, path},
		{"binding", xgo.Host{Bindings: ixgo2.Bindings{path: ixgo2.SourcePackage{}}}, path},
		{"symbol", xgo.Host{Bindings: ixgo2.Bindings{"other.Z": true, "other.A": nil}}, "other.A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := tc.host.Clone()
			bindings := ixgo2.Bindings{"other.A": 1, "other.Z": 2, "added": 3}
			err := tc.host.RegisterExtensions(staticExtension(path, "package ext", bindings))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(tc.host, before) {
				t.Fatal("host changed on rejected registration")
			}
			tc.host.AddPackage(path, "package ext", bindings)
			if tc.host.Frontend.Declarations[path] != "package ext" || tc.host.Bindings["other.A"] != 1 {
				t.Fatal("AddPackage should still allow replacements")
			}
		})
	}
}

func TestHostClone(t *testing.T) {
	base := func() xgo.Host {
		return xgo.Host{
			Bindings: ixgo2.Bindings{"lib": ixgo2.SourcePackage{"lib.go": "package lib"}},
			Frontend: xgofront.Config{
				API:          []byte("api"),
				GoxMod:       []byte("mod"),
				BuildTags:    []string{"host"},
				Builtins:     map[string]*types.Signature{"f": nil},
				Declarations: map[string]string{"pkg": "package pkg"},
				SourceDirs:   map[string]fs.FS{"other": fstest.MapFS{}},
			},
			Options: compiler.Options{
				BuildTags:   []string{"vm"},
				ScopedExits: []ixgo2.ScopedExit{{Code: 1}},
				Patches:     map[string]ixgo2.SourcePackage{"lib": {"patch.go": "package lib"}},
			},
		}
	}
	h := base()
	ext := h.Clone()
	delete(ext.Bindings["lib"].(ixgo2.SourcePackage), "lib.go")
	delete(ext.Bindings, "lib")
	ext.Frontend.API[0], ext.Frontend.GoxMod[0] = 0, 0
	ext.Frontend.BuildTags[0] = "ext"
	delete(ext.Frontend.Builtins, "f")
	delete(ext.Frontend.Declarations, "pkg")
	delete(ext.Frontend.SourceDirs, "other")
	ext.Options.BuildTags[0] = "ext"
	ext.Options.ScopedExits[0].Code++
	delete(ext.Options.Patches["lib"], "patch.go")
	delete(ext.Options.Patches, "lib")
	if !reflect.DeepEqual(h, base()) {
		t.Fatalf("extension changed original host: %+v", h)
	}
}

func TestCloneInitImports(t *testing.T) {
	imports := map[string][]string{"": {"first"}, "first": {"second"}}
	var log []string
	h := xgo.Host{
		Options:  compiler.Options{}.WithInitImports(imports),
		Bindings: ixgo2.Bindings{},
	}
	for _, name := range []string{"first", "second"} {
		h.Bindings[name] = ixgo2.SourcePackage{"p.go": "package " + name + ";func Record();func init(){Record()}"}
		h.Bindings[name+".Record"] = func() { log = append(log, name) }
	}
	clone := h.Clone()
	imports[""][0] = "second"
	delete(imports, "first")
	script := map[string][]byte{"main.xgo": []byte("func main(){}")}
	checkMain(t)(clone.Compile(script))
	checkMain(t)(h.Compile(script))
	if got := strings.Join(log, ","); got != "second,first,second" {
		t.Fatalf("cloned and original initialization order %s", got)
	}
}

func TestFrontendConfig(t *testing.T) {
	h := xgo.Host{Bindings: ixgo2.Bindings{"double": func(n int) int { return n * 2 }}}
	cfg, err := h.FrontendConfig()
	if err != nil {
		t.Fatal(err)
	}
	twice := cfg.Builtins["double"]
	if twice == nil {
		t.Fatal("missing declaration")
	}
	// Both explicit declarations and inferred names must survive the manual AST path.
	h.Frontend.Builtins = map[string]*types.Signature{"external": twice}
	cfg, err = h.FrontendConfig()
	if err != nil || cfg.Builtins["external"] != twice || !types.Identical(cfg.Builtins["double"], twice) {
		t.Fatalf("merged declarations %v, %v", cfg.Builtins, err)
	}
	delete(cfg.Builtins, "external")
	src, err := cfg.AST(map[string][]byte{"main.xgo": []byte("func Answer() int { return double(21) }")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := h.CompileAST(src)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	f, err := i.Bind("Answer")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := f.Call(); err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
	h.Bindings = nil
	cfg, err = h.FrontendConfig()
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg.Builtins, "external")
	if len(h.Frontend.Builtins) != 1 || h.Frontend.Builtins["external"] != twice {
		t.Fatal("modified original declarations")
	}
}

func TestGoImportBuildTags(t *testing.T) {
	root := fstest.MapFS{
		"go.mod":        {Data: []byte("module test.org/app")},
		"main.xgo":      {Data: []byte("import \"test.org/app/helper\"\nrecord helper.Value")},
		"helper/on.go":  {Data: []byte("//go:build feature\n\npackage helper\nimport \"test.org/lib\"\nconst Value=lib.Value")},
		"helper/off.go": {Data: []byte("//go:build !feature\n\npackage helper\nconst Value=1")},
	}
	lib := fstest.MapFS{
		"on.go":  {Data: []byte("//go:build feature\n\npackage lib\nconst Value=42")},
		"off.go": {Data: []byte("//go:build !feature\n\npackage lib\nconst Value=2")},
	}
	var got int
	h := xgo.Host{Bindings: ixgo2.Bindings{"record": func(n int) { got = n }}}
	h.Frontend.SourceDirs = map[string]fs.FS{"test.org/lib": lib}
	for _, want := range []int{1, 42, 1} {
		h.Options.BuildTags = nil
		if want == 42 {
			h.Options.BuildTags = []string{"feature"}
		}
		p, err := h.CompileFS(root)
		if err != nil {
			t.Fatal(err)
		}
		run(t, p)
		if got != want {
			t.Fatalf("tags %v: got %d, want %d", h.Options.BuildTags, got, want)
		}
	}
}
