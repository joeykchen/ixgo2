package upstream

import (
	"bytes"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/goplus/gogen"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

func xgoExportPaths(t *testing.T) map[string]string {
	t.Helper()
	exports := os.Getenv("IXGO_XGO_EXPORTS")
	if file := os.Getenv("IXGO_XGO_EXPORTS_FILE"); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		exports = strings.TrimSpace(string(data))
	}
	if exports == "" {
		t.Skip("use bench/align.sh to supply XGo package types")
	}
	paths := map[string]string{}
	for line := range strings.SplitSeq(exports, "\n") {
		name, file, ok := strings.Cut(line, "=")
		if !ok || file == "" {
			t.Fatalf("missing XGo export for %q", name)
		}
		paths[name] = file
	}
	return paths
}

// Share only the export index. XGo adds package-local method metadata
// to imported types, so each compilation needs a private importer.
func xgoFrontends(t *testing.T) func() xgofront.Config {
	t.Helper()
	paths := xgoExportPaths(t)
	return func() xgofront.Config {
		return xgofront.Config{Importer: xgoImporter(token.NewFileSet(), paths)}
	}
}

func xgoImporter(fset *token.FileSet, paths map[string]string) types.Importer {
	return importer.ForCompiler(fset, "gc", func(name string) (io.ReadCloser, error) {
		if paths[name] == "" {
			return nil, os.ErrNotExist
		}
		return os.Open(paths[name])
	})
}

func patchXGo(t *testing.T, cfg *xgofront.Config, target, path, src string) {
	t.Helper()
	owner := sourceImport{path, "patch.go", src}.checkTypes(t, cfg.Importer)
	var err error
	cfg.Importer, err = xgofront.WithPatch(cfg.Importer, target, owner)
	if err != nil {
		t.Fatal(err)
	}
}

func TestXGoFrontend(t *testing.T) {
	frontend := xgoFrontends(t)
	report := scanCorpus(t)
	for _, tc := range []struct{ test, filename, print string }{
		{"TestXGo", "main.xgo", "XGo\n"},
		{"TestGsh", "exec.gsh", ""},
		{"TestPackagePatch", "main.gsh", ""},
		{"TestPackagePatchNormalize", "main.gsh", ""},
		{"TestPackagePatchNoUse", "main.gsh", "exec ls [<HOME>]\n"},
		{"TestPackagePatchRun", "main.gsh", ""},
		{"TestPackagePatchNormalizeRun", "main.gsh", ""},
		{"TestGox", "Rect.gox", "Go+\n"},
		{"TestXGoInit", "Rect.gox", "{10 20 0 1.2}\n"},
		{"TestStringSlice", "main.xgo", "aaaaaaaaaa\nHELLO\n"},
		{"TestEcho", "main.xgo", "int\n"},
		{"TestBuiltin", "main.xgo", "int\n"},
		{"TestErrorWrap", "main.xgo", ""},
		{"TestIoxLines", "main.xgo", ""},
		{"TestBig", "main.xgo", "1/1\n"},
		{"tplGo", "main.xgo", "[1 2 3]\n"},
	} {
		source, test := tc.test, tc.test
		switch tc.test {
		case "tplGo":
			source = "tplDemo"
		case "TestPackagePatchRun", "TestPackagePatchNormalizeRun":
			source, test = "gshDemo", strings.TrimSuffix(tc.test, "Run")
		}
		inputs := report.XGoInputs[source]
		scripts := scriptsFor(report, gshTests, test, "main")
		if len(inputs) == 0 || len(inputs) != len(scripts) {
			t.Fatalf("%s: %d inputs, %d scripts", tc.test, len(inputs), len(scripts))
		}
		for i, input := range inputs {
			t.Run(tc.test, func(t *testing.T) {
				cfg := frontend()
				if tc.test == "TestBuiltin" {
					configureTypeOf(t, &cfg)
				}
				if strings.HasSuffix(tc.filename, ".gsh") {
					configureGsh(t, &cfg, test, report)
				}
				files := map[string][]byte{tc.filename: []byte(input)}
				checkXGoProgram(t, cfg, files, test, scripts[i], tc.print)
			})
		}
	}
}

// Compare the rendered file with the upstream golden, then compile the
// actual tree and run it against ixgo at two different instruction budgets.
func checkXGoProgram(t *testing.T, cfg xgofront.Config, files map[string][]byte, test, golden, print string) {
	t.Helper()
	got, err := cfg.Generate(files)
	if err != nil {
		t.Fatal(err)
	}
	if want := xgoGolden(golden); string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	runXGo(t, cfg, files, test, golden, print)
}

func runXGo(t *testing.T, cfg xgofront.Config, files map[string][]byte, test, reference, print string) {
	t.Helper()
	src, err := cfg.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	f := &replayFixture{test: test, out: &out}
	hosts := ixgo2.PrintBindings(&out)
	f.bindScript(hosts)
	if err := f.bindGsh(scanCorpus(t), hosts); err != nil {
		t.Fatal(err)
	}
	p, err := f.options.CompileAST(src.Fset, src.File, hosts)
	if err != nil {
		t.Fatal(err)
	}
	main := probe{name: "main"}
	c := call{
		Reference: main.reference(reference, f),
		Fast:      main.candidate(p, &out, limit, f),
		Step:      main.candidate(p, &out, 1, f),
	}
	want := "match"
	if test == "TestIoxLines" {
		want = "panic_match"
	} // The upstream reader is nil.
	if classify(c) != want || print != "" && c.Reference.Print != print {
		t.Fatalf("%+v", c)
	}
}

// In this test binary xgobuild and xgofront share the compiler's
// no-marker output. TestPlain checks the standalone frontend's marker.
// The only type spelling difference is the empty-interface result alias.
func xgoGolden(src string) string {
	return gogen.GeneratedHeader + strings.Replace(src, "(_xgo_ret interface{})", "(_xgo_ret any)", 1)
}

func configureTypeOf(t *testing.T, cfg *xgofront.Config) {
	t.Helper()
	pkg, err := cfg.Importer.Import("reflect")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Builtins = map[string]*types.Signature{"typeof": pkg.Scope().Lookup("TypeOf").(*types.Func).Signature()}
}

func TestXGoBuiltinTypeIdentity(t *testing.T) {
	cfg := xgoFrontends(t)()
	configureTypeOf(t, &cfg)
	const script = `import "reflect"
v := typeof(100)
echo v==reflect.TypeOf(100), v.Kind()==reflect.Int, v.Name()
`
	const reference = `package main
 import ("fmt";"reflect")
 func main(){v:=typeof(100);fmt.Println(v==reflect.TypeOf(100),v.Kind()==reflect.Int,v.Name())}`
	runXGo(t, cfg, map[string][]byte{"main.xgo": []byte(script)}, "TestBuiltin", reference, "true true int\n")
}
