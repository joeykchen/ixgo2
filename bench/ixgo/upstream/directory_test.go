package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/fsys"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Read the []byte literals written by the original test in declaration order.
func directorySources(t *testing.T, name string, count int) [][]byte {
	t.Helper()
	var data [][]byte
	for n := range ast.Preorder(fixtureBlock(t, "context_test.go", name)) {
		if c, ok := n.(*ast.CallExpr); ok && types.ExprString(c.Fun) == "[]byte" {
			data = append(data, []byte(fixtureString(t, c.Args[0])))
		}
	}
	if len(data) != count {
		t.Fatalf("%s: got %d source files, want %d", name, len(data), count)
	}
	return data
}

func TestReplayGoTestPackages(t *testing.T) {
	dir := directorySources(t, "TestRunDirAndTestPkg", 2)
	sample := directorySources(t, "TestRunTestPreservesTestingFlags", 1)
	both := directorySources(t, "TestLoadTestPackageXTestAndMain", 5)
	// The upstream test installs an unexported processor. Run its exact main
	// body, including the in-script check that the test function ran.
	ret := fixtureBlock(t, "context_test.go", "LoadMain").List[0].(*ast.ReturnStmt)
	format := fixtureString(t, ret.Results[0].(*ast.CallExpr).Args[0].(*ast.CallExpr).Args[0])
	for _, tc := range []struct {
		name  string
		names []string
		data  [][]byte
	}{
		{"ordinary", []string{"main.go"}, dir[:1]},
		{"empty", []string{"lib.go"}, dir[1:]},
		{"test-only", []string{"sample_test.go"}, sample},
		{"external", []string{"lib.go", "lib_test.go", "x_test.go"}, both[:3]},
		{"program", []string{"main.go", "main_test.go"}, both[3:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			verbose := testing.Verbose()
			path := t.TempDir()
			for j, name := range tc.names {
				if err := os.WriteFile(filepath.Join(path, name), tc.data[j], 0600); err != nil {
					t.Fatal(err)
				}
			}
			root := os.DirFS(path)
			var p *ixgo2.Program
			switch tc.name {
			case "ordinary":
				for _, name := range []string{path, filepath.Join(path, "main.go")} {
					if code, err := ixgo.NewContext(0).Run(name, nil); err != nil || code != 0 {
						t.Fatal(name, code, err)
					}
				}
				p, err = fsys.Compile(root, nil)
			case "empty":
				if err := ixgo.NewContext(0).RunTest(path, nil); err != nil {
					t.Fatal(err)
				}
				p, err = fsys.CompileTests(root, nil, compiler.Options{}, nil)
			default:
				p, err = fsys.CompileTests(root, nil, compiler.Options{}, func(pkg, ext string) (string, error) {
					if (ext != "") != (tc.name == "external") {
						t.Fatal("external package", ext)
					}
					return fmt.Sprintf(format, pkg), nil
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, prog := range []*ixgo2.Program{p, cachedProgram(t, p)} {
				for _, budget := range []int{1, limit} {
					if err := runHosted(t, prog, budget, false); err != nil {
						t.Fatal(err)
					}
				}
			}
			if wd, err := os.Getwd(); err != nil || wd != old || verbose != testing.Verbose() {
				t.Fatal("working directory or testing flags changed", wd, err)
			}
		})
	}
}

// The same test also binds Add and then requests a missing function.
// The generic corpus chooses main as the entry and does not cover those calls.
func TestReplayDirectoryBindings(t *testing.T) {
	var src string
	for n := range ast.Preorder(fixtureBlock(t, "context_test.go", "TestRunDirAndTestPkg")) {
		if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && types.ExprString(a.Lhs[0]) == "src" {
			src = fixtureString(t, a.Rhs[0])
		}
	}
	ref := loadReference(t, src)
	want, err := ref.RunFunc("Add", 1, 2)
	if err != nil || want != 3 {
		t.Fatal(want, err)
	}
	if _, err := ref.RunFunc("missing"); err == nil {
		t.Fatal("ixgo found missing")
	}
	p, err := compiler.Compile("main.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*ixgo2.Program{p, cachedProgram(t, p)} {
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		for _, budget := range []int{1, limit} {
			got, err := instructionCall(t, i, budget, "Add", ixgo2.Int(1), ixgo2.Int(2))
			if err != nil || got.Interface() != want {
				t.Fatal(got, err)
			}
			if _, err := i.Bind("missing"); err == nil {
				t.Fatal("ixgo2 found missing")
			}
		}
	}
}
