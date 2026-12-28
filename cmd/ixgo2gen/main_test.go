//go:build !js && !wasip1

package main

import (
	"bytes"
	"flag"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

func listExports(root, goos, arch string, imports []string) (exportFiles, error) {
	ctx, err := sourcefs.NewContext(buildcfg.Target{GOOS: goos, GOARCH: arch}, nil)
	if err != nil {
		return exportFiles{}, err
	}
	exports := newExports(ctx)
	var m manifest
	err = m.listExports(exports, root, imports, false)
	return exports, err
}

func testModule(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv("GOWORK", "off")
	dir := t.TempDir()
	tree := fstest.MapFS{}
	for name, src := range files {
		tree[name] = &fstest.MapFile{Data: []byte(src)}
	}
	if err := os.CopyFS(dir, tree); err != nil {
		t.Fatal(err)
	}
	return dir
}

func generatorCommand(args ...string) func(...string) error {
	return func(extra ...string) error {
		return run(flag.NewFlagSet("ixgo2gen", flag.ContinueOnError), append(args, extra...))
	}
}

func TestSubcommands(t *testing.T) {
	t.Setenv("IXGO2GEN_IMAGE", "")
	t.Setenv("IXGO2GEN_OVERLAY", "")
	parse := func(args string) (command, error) {
		var opt command
		flags := flag.NewFlagSet("ixgo2gen", flag.ContinueOnError)
		flags.SetOutput(new(bytes.Buffer))
		err := opt.parse(flags, strings.Fields(args))
		return opt, err
	}
	for _, tc := range []struct{ args, legacy string }{
		{"host -runtime -o gen -- ./lib", "-host -runtime -o gen -- ./lib"},
		{"ext -runtime -pkg ledger example.org/lib Open Read", "-runtime -pkg ledger -extension example.org/lib Open Read"},
		{"trim -image app.ixb -overlay out.json -bind host.json", "-host -runtime -image app.ixb -overlay out.json -bind host.json"},
		{"trim -image app.ixb -overlay out.json -extension example.org/lib Read", "-runtime -image app.ixb -overlay out.json -extension example.org/lib Read"},
		{"-- host ext trim", "-o api.zip host ext trim"},
	} {
		got, err := parse(tc.args)
		if err != nil {
			t.Fatal(tc.args, err)
		}
		want, err := parse(tc.legacy)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q resolved to %+v, want %+v (%v)", tc.args, got, want, err)
		}
	}
	got, err := parse("host -check -require approved.json")
	if err != nil {
		t.Fatal(err)
	}
	if !got.host || !got.check || got.require != "approved.json" || got.bind != "" {
		t.Fatalf("required manifest parsed as %+v", got)
	}
	for _, args := range []string{"ext", "ext -host fmt", "host -extension fmt", "trim -runtime", "trim", "trim -image app.ixb", "trim -overlay out.json"} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestSubcommandHelp(t *testing.T) {
	for mode, unavailable := range map[string]string{"host": "extension", "ext": "gox", "trim": "runtime"} {
		flags := flag.NewFlagSet("ixgo2gen", flag.ContinueOnError)
		var out bytes.Buffer
		flags.SetOutput(&out)
		if err := run(flags, []string{mode, "-h"}); err != flag.ErrHelp || !strings.Contains(out.String(), "ixgo2gen "+mode+" ") {
			t.Fatalf("%s help: %v\n%s", mode, err, out.String())
		}
		if flags.Lookup("init") != nil || flags.Lookup(unavailable) != nil {
			t.Fatalf("unexpected %s flags:\n%s", mode, out.String())
		}
	}
}

func TestCommandDefaults(t *testing.T) {
	for _, tc := range []struct {
		name               string
		cmd                command
		dir, gox, out, pkg string
	}{
		{"archive", command{args: []string{"fmt"}, pkgName: "ignored"}, ".", "", "api.zip", ""},
		{"bindings only", command{bind: "api.json", out: "lib.go"}, ".", "", "lib.go", ""},
		{"parent host", command{host: true, out: "gen"}, "", "gox.mod", filepath.Join("gen", "api.zip"), "gen"},
		{"explicit host", command{host: true, gox: "custom.mod", pkgName: "custom", out: "dir"}, ".", "custom.mod", filepath.Join("dir", "api.zip"), "custom"},
		{"manifest from module", command{initFile: "new.json"}, ".", "gox.mod", "api.zip", "project"},
		{"manifest from paths", command{initFile: "new.json", args: []string{"fmt"}}, ".", "", "api.zip", "project"},
		{"extension", command{extension: "fmt", args: []string{"Print"}}, ".", "", "bindings_gen.go", "project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt := tc.cmd
			if err := opt.resolve("", "project"); err != nil {
				t.Fatal(err)
			}
			if opt.dir != tc.dir || opt.gox != tc.gox || opt.out != tc.out || opt.pkgName != tc.pkg {
				t.Errorf("got directory %q, module %q, output %q, package %q", opt.dir, opt.gox, opt.out, opt.pkgName)
			}
		})
	}
}

func TestCommandConflicts(t *testing.T) {
	for _, tc := range []struct {
		cmd  command
		want string
	}{
		{command{host: true, objects: true, args: []string{"fmt"}}, "explicit import paths"},
		{command{host: true, bind: "api.json", hints: "rules.go"}, "-hints"},
		{command{host: true, objects: true, hooks: "Hooks"}, "-classhooks"},
		{command{host: true, hooks: "-", outputOptions: outputOptions{classAPI: "core"}}, "-classapi"},
		{command{host: true, hooks: "local", outputOptions: outputOptions{classAPI: "core"}}, "-classhooks"},
		{command{host: true, hooks: "Bad-Prefix"}, "-classhooks"},
		{command{outputOptions: outputOptions{classAPI: "core"}}, "-classapi"},
		{command{xgolib: true, bind: "api.json"}, "-xgolib"},
		{command{host: true, xgolib: true, objects: true}, "-xgolib"},
		{command{host: true, bind: "api.json", require: "approved.json"}, "mutually exclusive"},
		{command{extension: "fmt", initFile: "new.json"}, "-extension"},
		{command{extension: "fmt", out: "api.zip"}, ".go output"},
		{command{extension: "fmt", host: true}, "-extension"},
		{command{out: "example.go", args: []string{"strconv"}}, "-bind"},
		{command{out: "example.go", bind: "api.json", gox: "custom.mod"}, "-gox"},
		{command{outputOptions: outputOptions{runtime: true}}, "-runtime"},
		{command{host: true, outputOptions: outputOptions{runtime: true, image: "app.ixb"}}, "-overlay"},
	} {
		if err := tc.cmd.resolve("", "project"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: got %v, want %q", tc.cmd, err, tc.want)
		}
	}
}

func TestXGoLibrary(t *testing.T) {
	m := newManifest("host")
	ctx, _ := sourcefs.NewContext(buildcfg.Target{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}, nil)
	exports := newExports(ctx)
	if err := m.listExports(exports, ".", nil, true); err != nil {
		t.Fatal(err)
	}
	// Only direct imports belong in the archive, not the package that
	// lists them or their implementation dependencies.
	if exports.archives["github.com/qiniu/x/xgo/ng"] == "" || exports.archives["strconv"] == "" ||
		exports.archives[m.Base+"/imports"] != "" || exports.archives["internal/abi"] != "" {
		t.Fatalf("unexpected library archive: %v", exports.paths())
	}
	src, err := newGenerator().generateBindings(m, exports.Index, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "github.com/joeykchen/ixgo2/stdlib/xgolib", "ixgenBase.Bindings()")
	rejectSource(t, string(src), "strconv.Quote", "strings.Map", "json.Valid", "stringutil.Concat")

	m.omit = []string{"strings"}
	for name, want := range map[string]bool{
		"": false, "strings.Map": false, "example.com/strings.Map": false,
		"strconv.Atoi": true, "github.com/qiniu/x/stringutil.Concat": true,
	} {
		g := newGenerator()
		g.keep = map[string]bool{}
		if name != "" {
			g.keep[name] = true
		}
		src, err := g.generateBindings(m, exports.Index, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), xgoLibrary) != want {
			t.Errorf("image with %q, want preset %v\n%s", name, want, src)
		}
	}
	custom := newManifest("host")
	custom.Base = "example.com/other"
	if !custom.needsBase(map[string]bool{}) {
		t.Fatal("lost custom base")
	}

	// Package selections replace the preset, including a single .go file
	// that supplies none of the default symbols from its package.
	testGeneratedHost(t, "-host -runtime -xgolib -- strings strings github.com/qiniu/x/stringutil/diff.go", map[string]string{
		"gox.mod":      "xgo 1.8.0\nproject main.note Note example.org/host/note\n",
		"note/note.go": "package note; type Note struct{}; func (*Note) Open() {}",
		"host_test.go": `package host
import (
    "os"
    "testing"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestRun(t *testing.T) {
    h := NewHost()
    b := h.Bindings
    if b["github.com/qiniu/x/stringutil"] == nil || b["github.com/qiniu/x/stringutil.Concat"] != nil {
        t.Fatal("file selection did not replace the library package")
    }
    if b["strings.Map"] == nil || b["strconv.Quote"] == nil { t.Fatal("missing binding") }
    p, err := h.Compile(map[string][]byte{"main.xgo": []byte("import \"strconv\"\nn, err := strconv.Atoi(\"42\")\nif err != nil || n != 42 {panic(n)}")})
    if err != nil { t.Fatal(err) }
    data, err := ixgo2.MarshalBytecode(p)
    if err != nil { t.Fatal(err) }
    if err := os.WriteFile("ledger.ixb", data, 0600); err != nil { t.Fatal(err) }
    delete(b, "strconv.Atoi")
    p, err = NewHost().LoadBytecode(data)
    if err != nil { t.Fatal(err) }
    i, err := p.New()
    if err != nil { t.Fatal(err) }
    if code, err := i.RunMain(); code != 0 || err != nil { t.Fatal(code, err) }
}`,
		"runtime/specialized_test.go": `//go:build specialized
package runtime
import ("os"; "testing")
func TestRun(t *testing.T) {
    h := NewHost()
    if h.Bindings["strings.Map"] != nil || h.Bindings["github.com/qiniu/x/stringutil.Concat"] != nil {
        t.Fatal("reinstated overridden preset")
    }
    data,err := os.ReadFile("../ledger.ixb")
    if err != nil { t.Fatal(err) }
    if code,err := h.RunBytecode(data); code != 0 || err != nil { t.Fatal(code,err) }
}`,
	})
}

func TestXGoLibraryWithRequiredManifest(t *testing.T) {
	testGeneratedHost(t, "host -xgolib -require bindings.json", map[string]string{
		"gox.mod":       "xgo 1.8.0\n",
		"bindings.json": `{"package":"host","bindings":[{"path":"strings","names":["Map"]}]}`,
		"host_test.go": `package host
import (
    "testing"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestRequiredManifest(t *testing.T) {
    p, err := NewHost().Compile(map[string][]byte{"main.xgo": []byte("import \"strings\"\nif strings.map(func(r rune) rune { return r }, \"ok\") != \"ok\" { panic(1) }")})
    if err != nil { t.Fatal(err) }
    data, err := ixgo2.MarshalBytecode(p)
    if err != nil { t.Fatal(err) }
    q, err := NewHost().LoadBytecode(data)
    if err != nil { t.Fatal(err) }
    if code, err := q.RunMain(); code != 0 || err != nil { t.Fatal(code, err) }
}`,
	})
}

func TestParentHostPackage(t *testing.T) {
	dir := testModule(t, map[string]string{
		"go.mod":                 "module example.org/lib\ngo 1.26.0\n",
		"gox.mod":                "this outer project must not be selected",
		"api.go":                 "package lib; func Double(n int) int { return 2*n }",
		"app/gox.mod":            "xgo 1.8.0\nproject main.note Notebook example.org/lib/app\n",
		"app/app_js_wasm.go":     "package app; type Notebook struct{}; func (*Notebook) Open() {}",
		"app/app_linux_amd64.go": "//go:build feature\n\npackage app; type Notebook struct{}; func (*Notebook) Close() {}",
		"app/host/go.mod":        "module example.org/host\ngo 1.26.0\n",
	})
	t.Chdir(filepath.Join(dir, "app", "host"))
	cmd := generatorCommand("-host")
	// Package arguments follow gox.mod, while output stays in the host.
	if err := cmd(".."); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-check", "-o", ".", "-dir", "..", "-goos", "js", "-goarch", "wasm", "example.org/lib"); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-goos", "linux", "-goarch", "amd64", "-tags", "feature", ".."); err != nil {
		t.Fatal(err)
	}
	if src, err := os.ReadFile("bindings_gen.go"); err != nil || !bytes.Contains(src, []byte("Close")) || bytes.Contains(src, []byte("Open")) ||
		!bytes.Contains(src, []byte(`GOOS: "linux", GOARCH: "amd64"`)) || !bytes.Contains(src, []byte(`"feature"`)) {
		t.Fatalf("unexpected native bindings: %v\n%s", err, src)
	}
	for _, flag := range []string{"-dir=.", "-gox=gox.mod"} {
		if err := cmd(flag); !os.IsNotExist(err) {
			t.Fatalf("%s should disable parent lookup: %v", flag, err)
		}
	}
}

func TestBindingsOnly(t *testing.T) {
	dir := t.TempDir()
	exports, err := listExports(".", runtime.GOOS, runtime.GOARCH, []string{"strconv"})
	if err != nil {
		t.Fatal(err)
	}
	spec := newManifest("example", packageBindings{Path: "strconv", Names: []string{"Atoi"}})
	generate := func(file string, m manifest) error {
		return generateOutputs(filepath.Join(dir, file), nil, exports, m, outputOptions{})
	}
	if err := generate("example.go", manifest{}); err == nil {
		t.Fatal("missing manifest")
	}
	if err := generate("example.go", spec); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("%v: %v", files, err)
	}
	if err := generate("api.zip", spec); err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Equal(read("example.go"), read("bindings_gen.go")) {
		t.Fatal("Go output differs from combined generation")
	}
}

// A class package can expose only methods. No Go package functions are
// needed to initialize a manifest or emit its reviewed bindings.
func calendar(t *testing.T) func(...string) error {
	t.Helper()
	dir := testModule(t, map[string]string{
		"go.mod":  "module example.org/calendar\n\ngo 1.26.0\n",
		"gox.mod": "xgo 1.8.0\n\nproject main.plan Plan example.org/calendar\nclass -embed *.task Task\n",
		"calendar.go": `package calendar
			type Plan struct{}
			type Task struct{}
			func (*Plan) Open() {}
			func (*Plan) Close() {}
			func (*Task) Open() {}
		`,
	})
	return generatorCommand("-dir", dir)
}

func TestDiscoverHostObjects(t *testing.T) {
	cmd := calendar(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "objects.json")
	if err := cmd("-init", file, "-objects"); err != nil {
		t.Fatal(err)
	}
	spec, err := readManifest(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Bindings) != 1 || len(spec.Bindings[0].ProxyTypes) != 0 ||
		strings.Join(spec.Bindings[0].Objects["Plan"].Methods, ",") != "Close,Open" ||
		strings.Join(spec.Bindings[0].Objects["Task"].Methods, ",") != "Open" {
		t.Fatalf("unexpected objects %+v", spec)
	}
	if err := cmd("-objects", "-bind", file); err == nil || !strings.Contains(err.Error(), "-init") {
		t.Fatalf("-objects outside discovery: %v", err)
	}
	if err := cmd("-bind", file, "-gox", "gox.mod", "-o", filepath.Join(dir, "api.zip")); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidInit(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bindings.json")
	cmd := generatorCommand("-init", file)
	for _, args := range [][]string{
		{"-unknown"}, {"-host"}, {"-check"}, {"-bind", file},
		{"-gox", "gox.mod", "example.org/calendar"},
	} {
		if err := cmd(args...); err == nil || !strings.Contains(err.Error(), args[0]) {
			t.Errorf("-init with %v: %v", args, err)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("unexpected output: %v", err)
	}
}

func TestClassManifest(t *testing.T) {
	cmd := calendar(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "bindings.json")
	if err := cmd("-init", file); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-init", file, "-gox", "gox.mod"); !os.IsExist(err) {
		t.Fatalf("manifest overwrite: %v", err)
	}
	spec, err := readManifest(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Bindings) != 1 || len(spec.Bindings[0].ProxyTypes) != 2 || len(spec.Imports) != 0 {
		t.Fatalf("unexpected manifest %+v", spec)
	}
	if err := cmd("-bind", file, "-gox", "gox.mod", "-o", filepath.Join(dir, "api.zip")); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-require", file, "-gox", "gox.mod", "-o", filepath.Join(dir, "api.zip"), "-check"); err != nil {
		t.Fatalf("reviewed manifest check: %v", err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "bindings_gen.go"))
	if err != nil || !bytes.Contains(src, []byte("func Bindings() ixgo2.Bindings")) {
		t.Fatalf("generated bindings: %v, %s", err, src)
	}
}

func TestArchiveOnly(t *testing.T) {
	cmd := calendar(t)
	dir := t.TempDir()
	if err := cmd("-o", filepath.Join(dir, "api.zip"), "-gox", "gox.mod", "."); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != "api.zip" {
		t.Fatalf("unexpected output %v: %v", files, err)
	}
}

func TestInvalidBindingPreservesOutput(t *testing.T) {
	cmd := calendar(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "bindings.json")
	api := filepath.Join(dir, "api.zip")
	src := filepath.Join(dir, "bindings_gen.go")
	const bad = `{"package":"host","bindings":[{"path":"example.org/calendar","names":["Missing"]}]}`
	const original = "existing"
	for path, data := range map[string]string{file: bad, api: original, src: original} {
		if err := os.WriteFile(path, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd("-bind", file, "-o", api); err == nil || !strings.Contains(err.Error(), "example.org/calendar.Missing") {
		t.Fatalf("missing symbol context: %v", err)
	}
	for _, path := range []string{api, src} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != original {
			t.Errorf("changed %s after failed generation: %q, %v", path, data, err)
		}
	}
}

func checkStaleOutput(t *testing.T, path string, check func() error) {
	t.Helper()
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := check(); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("expected stale output %s, got %v", path, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("check modified %s: %q, %v", path, got, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := check(); !os.IsNotExist(err) {
		t.Fatalf("expected missing %s, got %v", path, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("check recreated %s", path)
	}
}

func TestCheckOutputs(t *testing.T) {
	cmd := calendar(t)
	file := filepath.Join(t.TempDir(), "bindings.json")
	if err := cmd("-init", file); err != nil {
		t.Fatal(err)
	}
	t.Run("go generate", func(t *testing.T) {
		t.Setenv("IXGO2GEN_CHECK", "1")
		out := filepath.Join(t.TempDir(), "bindings_gen.go")
		checkStaleOutput(t, out, func() error { return cmd("-o", out, "-bind", file) })
		if err := cmd("-check=false", "-o", out, "-bind", file); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct {
		out         string
		args, files []string
	}{
		{"host.go", []string{"-bind", file}, []string{"host.go"}},
		{"types.zip", []string{"-gox", "gox.mod", "."}, []string{"types.zip"}},
		{"api.zip", []string{"-bind", file, "-gox", "gox.mod"}, []string{"bindings_gen.go", "api.zip"}},
	} {
		t.Run(tc.out, func(t *testing.T) {
			dir := t.TempDir()
			args := append([]string{"-o", filepath.Join(dir, tc.out)}, tc.args...)
			check := func() error { return cmd(append([]string{"-check"}, args...)...) }
			for _, name := range tc.files {
				if err := cmd(args...); err != nil {
					t.Fatal(err)
				}
				if err := check(); err != nil {
					t.Fatal(err)
				}
				checkStaleOutput(t, filepath.Join(dir, name), check)
			}
		})
	}
}

func TestExportWorkspace(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	root := testModule(t, map[string]string{
		"go.work":        "go 1.26.0\nuse ./app\nreplace example.org/lib => ./lib\n",
		"app/go.mod":     "module example.org/app\ngo 1.26.0\nrequire example.org/lib v0.0.0\nreplace example.org/lib => ../old\n",
		"app/api.go":     "package app; import \"example.org/lib\"; const Version = lib.Version",
		"lib/go.mod":     "module example.org/lib\ngo 1.26.0\n",
		"lib/version.go": "package lib; const Version=2",
		"old/go.mod":     "module example.org/lib\ngo 1.26.0\n",
		"old/version.go": "package lib; const Version=1",
	})
	for _, tc := range []struct{ work, dep, version string }{
		{"", "old", "1"},
		{"off", "old", "1"},
		{filepath.Join(root, "go.work"), "lib", "2"},
	} {
		t.Setenv("GOWORK", tc.work)
		files, err := listExports(filepath.Join(root, "app"), "js", "wasm", []string{"example.org/app"})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(files.Inputs, filepath.Join(root, tc.dep, "go.mod")) {
			t.Errorf("GOWORK=%q: missing %s/go.mod in inputs", tc.work, tc.dep)
		}
		pkg, err := files.Import("example.org/app")
		if err != nil {
			t.Fatal(err)
		}
		if got := pkg.Scope().Lookup("Version").(*types.Const).Val().ExactString(); got != tc.version {
			t.Errorf("GOWORK=%q: got version %s, want %s", tc.work, got, tc.version)
		}
	}
}

func TestBindSourceImports(t *testing.T) {
	dir := testModule(t, map[string]string{
		"go.mod": "module example.org/lib\n\ngo 1.26.0\n",
		"source.go": `package lib
			import (
				"bytes"
				alias "example.org/lib/helpers"
				"example.org/lib/internal/hook"
				"example.org/lib/internal/selected"
				"example.org/lib/document"
				"example.org/lib/manual"
				"example.org/lib/metadata"
				"example.org/lib/sizes"
			)
			func Render(d document.Doc) {
				otherFile()
				alias.Write()
				hook.Yield()
				selected.Tick()
				_ = alias.Read
				d.Title()
				manual.Extra()
				metadata.Describe()
				_ = measure.Count()
				_ = bytes.Equal(nil,nil)
			}
			func shadow(alias struct{Hidden func()}) {alias.Hidden()}
		`,
		"second.go": `package lib
			import . "example.org/lib/helpers"
			func Details(){ Write(); About() }
		`,
		"unselected.go": `package lib
			import "example.org/lib/helpers"
			func otherFile(){helpers.Hidden()}
		`,
		"helpers/api.go": `package helpers
			func Write(){}
			func Read(){}
			func About(){}
			func Hidden(){}
		`,
		"internal/hook/api.go":     "package hook; func Yield() {}",
		"internal/selected/api.go": "package selected; func Tick() {}",
		"document/api.go": `package document
			type Doc struct{}
			func (Doc) Title(){}
			func Title(){}
		`,
		"manual/api.go": `package manual
			func Grant(){}
			func Extra(){}
		`,
		"metadata/api.go": `package metadata
			func Describe(){}
		`,
		"sizes/api.go": `package measure
			func Count() int {return 1}
			func Another(){}
		`,
	})
	m := newManifest("host",
		packageBindings{Path: "example.org/lib", SourceFiles: []string{"source.go", "second.go"}},
		packageBindings{Path: "example.org/lib/manual", Names: []string{"Grant"}},
		packageBindings{Path: "example.org/lib/internal/selected", Names: []string{"Tick"}},
	)
	m.Imports = []string{"example.org/lib/metadata"}
	files, err := listExports(dir, "js", "wasm", m.importPaths(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := append([]packageBindings(nil), m.Bindings...)
	want = append(want,
		packageBindings{Path: "example.org/lib/helpers", Names: []string{"About", "Read", "Write"}},
		packageBindings{Path: "example.org/lib/internal/hook", Names: []string{"Yield"}},
		packageBindings{Path: "example.org/lib/sizes", Names: []string{"Count"}},
	)
	for range 2 {
		if err := m.bindSourceImports(dir, files); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(m.Bindings, want) {
			t.Fatalf("got grants %+v, want %+v", m.Bindings, want)
		}
	}
	if files.archives["example.org/lib/internal/hook"] != "" {
		t.Fatal("internal implementation dependency exposed to scripts")
	}
	for _, p := range []string{"bytes", "example.org/lib/document", "example.org/lib/helpers", "example.org/lib/sizes", "example.org/lib/internal/selected"} {
		if files.archives[p] == "" || files.Dirs[p] == nil {
			t.Errorf("missing metadata for %s", p)
		}
	}
	// Emission must reuse the files checked above even if the package changes.
	if err := os.WriteFile(filepath.Join(dir, "second.go"), []byte("invalid source"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := newGenerator().generateBindings(m, files.Index, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSourceImportPaths(t *testing.T) {
	const path = "example.org/lib"
	root := fstest.MapFS{"a.go": {Data: []byte(`package main; import "../outside"`)}}
	files := packageExports(path, root)
	for _, tc := range []struct{ name, want string }{
		{"../a.go", "invalid package source"},
		{"out/a.go", "invalid package source"},
		{"*.go", "invalid package source"},
		{"a.go", "invalid import path"},
	} {
		m := newManifest("", packageBindings{Path: path, SourceFiles: []string{tc.name}})
		err := m.bindSourceImports(".", files)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s got %v, want %s", tc.name, err, tc.want)
		}
	}
}

func TestRuntimeImportCycle(t *testing.T) {
	dir := testModule(t, map[string]string{
		"go.mod":         "module example.org/mod\ngo 1.26.0\n",
		"gox.mod":        "xgo 1.8.0\n",
		"api.go":         "package host; func Sum(x,y int) int {return x+y}",
		"runtime/api.go": "package runtime; func Sum(x,y int) int {return x+y}",
		"bindings.json":  `{"package":"host","bindings":[{"path":"example.org/mod/runtime","names":["Sum"]}]}`,
	})
	cmd := generatorCommand("-dir", dir, "-runtime")
	for _, args := range [][]string{
		{"-extension", "example.org/mod/runtime", "-pkg", "host", "-o", filepath.Join(dir, "ext.go")},
		{"-extension", "example.org/mod", "-pkg", "host", "-o", filepath.Join(dir, "ext.go")},
		{"-host", "-bind", filepath.Join(dir, "bindings.json"), "-o", dir},
	} {
		if err := cmd(args...); err == nil || !strings.Contains(err.Error(), "import cycle") {
			t.Fatalf("%v: expected import cycle, got %v", args, err)
		}
	}
}

func TestSwitchExtensionMode(t *testing.T) {
	dir := testModule(t, map[string]string{
		"go.mod":     "module example.org/mod\ngo 1.26.0\n",
		"api/api.go": "package api; func Sum(x,y int) int {return x+y}",
	})
	file := func(name string) string { return filepath.Join(dir, name+"_gen.go") }
	cmd := generatorCommand("-dir", dir, "-extension", "example.org/mod/api", "-pkg", "host", "-o", file("ext"))
	if err := cmd("-runtime"); err != nil {
		t.Fatal(err)
	}
	src := file("runtime/ext")
	original, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{nil, {"-check"}} {
		if err := cmd(flags...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("residual %s: %v", src, err)
	}
	if err := os.WriteFile(src, original, 0644); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-check"); err == nil || !strings.Contains(err.Error(), "obsolete") {
		t.Fatalf("expected stale variant: %v", err)
	}
	if err := os.WriteFile(src, []byte("package runtime\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cmd(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(src); err != nil || string(got) != "package runtime\n" {
		t.Fatal("modified handwritten file", err)
	}
}

func TestPresetIndexesLocalPackages(t *testing.T) {
	root := testModule(t, map[string]string{
		"go.mod":             "module example.org/demo\ngo 1.26.0\n",
		"library/imports.go": "package library; import _ \"example.org/demo/extra\"",
		"extra/native.go":    "package extra; func API() {}",
		"app/app.go":         "package app; func Main() {}",
	})
	ctx, err := sourcefs.NewContext(buildcfg.Target{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	exports := newExports(ctx)
	requests := []string{"example.org/demo/app", "example.org/demo/extra"}
	imports, err := exports.Preset(root, "example.org/demo/library", requests)
	if err != nil || len(imports) != 1 || imports[0] != requests[1] {
		t.Fatal("preset includes more than its direct imports", imports, err)
	}
	// Neither a local package nor an explicit preset selection needs another query.
	got, err := exports.Resolve(filepath.Join(root, "missing"), requests)
	if err != nil || !slices.Equal(got, requests) {
		t.Fatal("redundant go list invocation", got, err)
	}
}

func TestOutputConflicts(t *testing.T) {
	const manifest = `{"package":"demo","bindings":[{"path":"strconv","names":["Atoi"]}]}`
	const native = `{"package":"demo","bindings":[{"path":"example.org/demo/lib","source_files":["shared.go"]}]}`
	const adapter = "package demo; func AddOne(n int) int { return n+1 }"
	inputs := map[string]string{
		"go.work":       "go 1.26.0\nuse .\n",
		"metadata":      "xgo 1.8.0\n",
		"nested/go.mod": "module example.org/frontend\ngo 1.26.0\n",
		"go.mod":        "module example.org/demo\ngo 1.26.0\nrequire example.org/frontend v0.0.0\nreplace example.org/frontend => ./nested\n",
		"nested/p.go":   "package frontend; func Shared() int {return 42}",
		"nested.json":   `{"package":"demo","bindings":[{"path":"example.org/frontend","names":["Shared"]}]}`,
		"native.json":   native,
		"names.json":    `{"package":"demo","bindings":[{"path":"example.org/demo/lib","names":["Shared"]}]}`,
		"lib/shared.go": "package lib; func Shared() int {return 11}",
		"api.json":      manifest,
		"adapters.go":   adapter,
	}
	dir := testModule(t, inputs)
	t.Chdir(dir)
	cmd := generatorCommand()
	reject := func(args ...string) {
		t.Helper()
		if err := cmd(args...); err == nil || !strings.Contains(err.Error(), "overwrite input") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	reject("-bind", "api.json", "-o", "api.json")
	reject("-bind", "native.json", "-o", "lib/shared.go")
	reject("-bind", "names.json", "-o", "lib/shared.go")
	reject("-bind", "api.json", "-o", "go.mod")
	reject("-bind", "nested.json", "-o", "nested/go.mod")
	// The split runtime resolves its import path from the nested output module.
	reject("-host", "-runtime", "-gox", "metadata", "-bind", "api.json", "-o", "nested/go.mod")
	reject("-bind", "api.json", "-gox", "metadata", "-o", "metadata")
	reject("-extension", "strconv", "-pkg", "demo", "-o", "adapters.go", "Atoi")
	for name, link := range map[string]func(string, string) error{"hardlink.zip": os.Link, "symlink.zip": os.Symlink} {
		if err := link("api.json", name); err != nil {
			t.Fatal(err)
		}
		reject("-bind", "api.json", "-o", name)
	}
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	reject("-bind", "api.json", "-o", "go.work")
	t.Setenv("GOWORK", "off")
	for name, want := range inputs {
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s changed: %v", name, err)
		}
	}
	for _, name := range []string{"bindings_gen.go", "nested/bindings_gen.go", "nested/runtime/bindings_gen.go"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("unexpected sibling output %s: %v", name, err)
		}
	}
	if err := cmd("-bind", "api.json", "-o", "new/out.go", "-check"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := os.Stat("new"); !os.IsNotExist(err) {
		t.Fatalf("check created a directory: %v", err)
	}
	if err := cmd("-bind", "api.json", "-o", "new/out.go"); err != nil {
		t.Fatal(err)
	}
}

func TestOutputIdentityBeforeWrites(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("existing", []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	duplicate := "new.go"
	if _, err := os.Stat("EXISTING"); err == nil {
		duplicate = "NEW.go"
	}
	err := (outputOptions{}).publish(nil, artifact{"existing", []byte("new")}, artifact{"new.go", []byte("one")}, artifact{duplicate, []byte("two")})
	if err == nil || !strings.Contains(err.Error(), "duplicate output") {
		t.Fatal(err)
	}
	if _, err := os.Stat("new.go"); !os.IsNotExist(err) {
		t.Fatalf("left reservation: %v", err)
	}
	if data, err := os.ReadFile("existing"); err != nil || string(data) != "unchanged" {
		t.Fatalf("wrote before validation: %s, %v", data, err)
	}
}
