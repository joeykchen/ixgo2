package upstream

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
)

// A pointer to the embedded wrapper has the same layout as *T.
func boxLayout[T any]() []any {
	var b struct {
		Pad   byte
		Inner *T
		Tail  T
	}
	return []any{unsafe.Sizeof(b), unsafe.Alignof(b), unsafe.Offsetof(b.Inner), unsafe.Offsetof(b.Tail)}
}

// Exercise generic layouts through a separate file, without depending on
// ixgo's private representation of the rewritten calls.
func TestReplayLayoutAST(t *testing.T) {
	const file = "internal/unsaferewrite/rewrite_test.go"
	report := scanCorpus(t)
	for _, tc := range []struct {
		file, test, pkg, probe string
		want                   []any
	}{
		{file, "TestRewrite", "p", "", []any{unsafe.Sizeof(int64(0)), uintptr(2), unsafe.Sizeof(int64(0)) + unsafe.Alignof(int64(0)), uintptr(8)}},
		{"context_test.go", "TestGenericUnsafeImportedSource", "layout", "", append(boxLayout[int16](), boxLayout[any]()...)},
		{file, "TestExternalLayoutPaths", "main", `
func Probe() (uintptr, uintptr) { return layout([3]uint16{}) }`, []any{uintptr(6), uintptr(2)}},
		{"context_test.go", "TestExternalLayoutAST", "main", `
func Probe() (bool, uintptr) { return Answer(), Box[uint16]{}.Layout() }`, []any{true, uintptr(6)}},
	} {
		t.Run(tc.test, func(t *testing.T) {
			var src string
			probe := "package " + tc.pkg + tc.probe
			for _, s := range report.Scripts {
				if s.Path != tc.file || s.Test != tc.test || s.Package != tc.pkg {
					continue
				}
				if src != "" {
					t.Fatal("duplicate layout script")
				}
				src = s.Source
				if tc.probe == "" {
					probe = companions[packageKey{tc.test, tc.pkg}].src
					r := replay(s, report)
					want := []string{typedValue(tc.want, len(tc.want))}
					if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Name != "Probe[host]" || !slices.Equal(r.Calls[0].Reference.Values, want) {
						t.Fatalf("want %s, got %+v", want, r)
					}
				}
			}
			if src == "" {
				t.Fatal("missing layout script")
			}
			run := func(t *testing.T) { checkLayoutAST(t, src, probe, tc.want) }
			t.Run("original", run)
			if strings.Contains(src, "import u ") {
				src = strings.ReplaceAll(strings.Replace(src, "import u ", "import . ", 1), "u.", "")
				t.Run("dot", run)
			}
		})
	}
}

func checkLayoutAST(t *testing.T, src, probe string, want []any) {
	fs := token.NewFileSet()
	files := map[string]string{"layout.go": src, "probe.go": probe}
	syntax := map[string]*ast.File{}
	for name, text := range files {
		file, err := parser.ParseFile(fs, name, text, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		syntax[name] = file
	}
	file := syntax["layout.go"]
	pkg := &ast.Package{Name: file.Name.Name, Files: syntax}
	printFile := func() string {
		var out bytes.Buffer
		if err := printer.Fprint(&out, fs, file); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	before, nodes := printFile(), slices.Collect(ast.Preorder(file))
	unchanged := func(engine string) {
		t.Helper()
		if before != printFile() || !slices.Equal(nodes, slices.Collect(ast.Preorder(file))) {
			t.Fatalf("%s changed caller AST", engine)
		}
	}
	p, err := compiler.CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Each pass reuses the same caller AST and starts fresh interpreters.
	for _, budget := range []int{limit, 1} {
		ctx := ixgo.NewContext(ixgo.DisableCustomBuiltin)
		ctx.FileSet = fs
		code, err := ctx.LoadAstPackage(pkg.Name, pkg)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := ctx.NewInterp(code)
		if err != nil {
			t.Fatal(err)
		}
		defer ref.UnsafeRelease()
		if err := ref.RunInit(); err != nil {
			t.Fatal(err)
		}
		unchanged("ixgo")
		// CompileAST accepts one file. Run the probe via CompileFiles above.
		if _, err := compiler.CompileAST(fs, file, nil); err != nil {
			t.Fatal(err)
		}
		unchanged("ixgo2")
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		pair := instructionPair{t, ref, i, budget}
		a, b := pair.run("Probe"), pair.call("Probe").Interface()
		if !reflect.DeepEqual(a, ixgo.Tuple(want)) || !reflect.DeepEqual(b, want) {
			t.Fatalf("budget=%d ixgo=%#v ixgo2=%#v want %#v", budget, a, b, want)
		}
	}
}
