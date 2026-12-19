package upstream

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/testdata/info"
	"github.com/goplus/ixgo/testdata/pkg"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const (
	dataPath    = "github.com/goplus/ixgo/testdata/"
	appPackage  = dataPath + "pkg"
	infoPackage = dataPath + "info"
)

// These two tests call native testdata packages on the reference side.
func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Path: infoPackage, Name: "info",
		NamedTypes: map[string]reflect.Type{"MyInfo": reflect.TypeFor[info.MyInfo]()},
		Interfaces: map[string]reflect.Type{"Info": reflect.TypeFor[info.Info]()},
		Funcs:      map[string]reflect.Value{"NewInfo": reflect.ValueOf(info.NewInfo)},
	})
	ixgo.RegisterPackage(&ixgo.Package{
		Path: appPackage, Name: "pkg",
		NamedTypes: map[string]reflect.Type{"App": reflect.TypeFor[pkg.App]()},
		Funcs:      map[string]reflect.Value{"RunApp": reflect.ValueOf(pkg.RunApp), "RunTest": reflect.ValueOf(pkg.RunTest)},
	})
}

// The second column is either the package name of a sibling literal in
// the same test, or the exact file relative to its testdata directory.
type packageInput struct{ path, source string }
type packageKey struct{ test, pkg string }

func testPackage(file string) packageInput {
	return packageInput{dataPath + filepath.ToSlash(filepath.Dir(file)), file}
}

var packageInputs = map[packageKey][]packageInput{
	{"TestLinknameVar", "main"}:                      {{"pkg", "pkg"}},
	{"TestLinknameSource", "main"}:                   {{"pkg", "pkg"}},
	{"TestLinknameError1", "main"}:                   {{"pkg", "pkg"}},
	{"TestLinknameError2", "main"}:                   {{"pkg", "pkg"}},
	{"TestLinknameError3", "main"}:                   {{"pkg", "pkg"}},
	{"TestInstructionExclusiveLinknameInit", "main"}: {{"pkg", "pkg"}},

	{"TestAddImport", "main"}:                                 {{"pkg", "pkg"}},
	{"TestGenericUnsafeImportedSource", "main"}:               {{"layout", "layout"}},
	{"TestCompilerGetSymbolAmbiguousPackage", "main"}:         {{"example.com/one", "shared"}, {"example.com/two", "shared"}},
	{"TestBuildContext", "main"}:                              {{"mypkg", "mypkg"}},
	{"TestCustomAutoLambdas", "main"}:                         {{"example.com/tspx", "tspx"}},
	{"TestExtractMethodSetDistinctUnexportedMethods", "b"}:    {{"test/a", "a"}},
	{"TestExtractMethodSetDistinctUnexportedMethods", "main"}: {{"test/a", "a"}, {"test/b", "b"}},
	{"TestAddImportDir", "main"}:                              {{"ixgo/pkg", "pkg/pkg.go"}},
	{"TestLoadImport", "main"}:                                {testPackage("loadimport/pkg.go")},
	{"TestScopedExit", "main"}:                                {testPackage("scopedexit/host.go")},
	{"TestStructEmbed", "main"}:                               {{infoPackage, "info/info.go"}},
	{"TestEmbedImethod", "main"}:                              {{appPackage, "pkg/pkg.go"}},
	{"TestEmbedImethod2", "main"}:                             {{"github.com/goplus/ixgo/testdata2/pkg", "pkg/pkg.go"}},
}

type sourceImport struct{ path, file, src string }

func (p packageInput) load(s corpus.Script, report *corpus.Report) (sourceImport, error) {
	if strings.HasSuffix(p.source, ".go") {
		name := filepath.Join(os.Getenv("IXGO_TEST_ROOT"), "testdata", p.source)
		data, err := os.ReadFile(name)
		return sourceImport{p.path, name, string(data)}, err
	}
	src := scriptsFor(report, s.Path, s.Test, p.source)
	if len(src) != 1 {
		return sourceImport{}, fmt.Errorf("%s: got %d sources for %s", s.Test, len(src), p.path)
	}
	return sourceImport{p.path, p.source + ".go", src[0]}, nil
}

func (f *replayFixture) attachImports(s corpus.Script, report *corpus.Report, hosts ixgo2.Bindings) error {
	for _, p := range packageInputs[packageKey{s.Test, s.Package}] {
		imp, err := p.load(s, report)
		if err != nil {
			return err
		}
		hosts[imp.path] = ixgo2.SourcePackage{filepath.Base(imp.file): imp.src}
		f.imports = append(f.imports, imp)
	}
	return nil
}

func (i sourceImport) register(ctx *ixgo.Context) error {
	switch i.path {
	case infoPackage, appPackage:
		return nil // native testdata on this side
	case "ixgo/pkg":
		return ctx.AddImport(i.path, filepath.Dir(i.file))
	case dataPath + "loadimport":
		ctx.Lookup = func(_, path string) (string, bool) { return filepath.Dir(i.file), path == i.path }
		return nil
	case "mypkg":
		// Match the in-memory build context without writing a package to disk.
		name := i.path + "/" + i.file
		files := fstest.MapFS{name: {Data: []byte(i.src), Mode: 0644}}
		info, err := fs.Stat(files, name)
		if err != nil {
			return err
		}
		ctx.Lookup = func(_, path string) (string, bool) { return i.path, path == i.path }
		ctx.BuildContext.IsDir = func(path string) bool { return path == i.path }
		ctx.BuildContext.ReadDir = func(dir string) ([]fs.FileInfo, error) {
			if dir != i.path {
				return nil, nil
			}
			return []fs.FileInfo{info}, nil
		}
		ctx.BuildContext.OpenFile = func(path string) (io.ReadCloser, error) { return files.Open(filepath.ToSlash(path)) }
		return nil
	}
	return ctx.AddImportFile(i.path, filepath.Base(i.file), i.src)
}

// As in the original tests, exercise both native and source-defined embedded
// methods with all three reference modes.
func TestReplayEmbeddedMethods(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Path != "interp_test.go" || s.Package != "main" || (s.Test != "TestEmbedImethod" && s.Test != "TestEmbedImethod2") {
			continue
		}
		t.Run(s.Test, func(t *testing.T) {
			var f replayFixture
			var out bytes.Buffer
			p, err := f.compile(s, report, ixgo2.PrintBindings(&out))
			if err != nil {
				t.Fatal(err)
			}
			if err := runHosted(t, p, 1, false); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []ixgo.Mode{ixgo.OptionLoadDefaultImethod, ixgo.OptionLoadRutimeImethod, ixgo.OptionLoadAllImethod} {
				ctx := ixgo.NewContext(mode)
				var ref bytes.Buffer
				ctx.SetPrintOutput(&ref)
				if err := f.register(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := ctx.RunFile("main.go", s.Source, nil); err != nil {
					t.Fatal(err)
				}
				if ref.Len() == 0 || ref.String() != out.String() {
					t.Fatalf("mode %v: ixgo %q, ixgo2 %q", mode, ref.String(), out.String())
				}
			}
		})
	}
}
