package upstream

import (
	"go/ast"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func checkSourceRejection(t *testing.T, file, src, reason string) {
	t.Helper()
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	f, err := ctx.ParseFile(file, src)
	if err != nil {
		t.Fatal(err)
	}
	_, got := compiler.Compile(file, src, nil)
	checkRejection(t, ctx, f, got, reason)
}

// Errors may surface while loading the AST or binding the interpreter.
// Compare public diagnostics, including the source position, across stages.
func checkRejection(t *testing.T, ctx *ixgo.Context, file *ast.File, got error, reason string) {
	t.Helper()
	pkg, ref := ctx.LoadAstFile(file.Name.Name, file)
	if ref == nil {
		var i *ixgo.Interp
		i, ref = ctx.NewInterp(pkg)
		if ref == nil {
			i.UnsafeRelease()
			t.Fatal("ixgo accepted invalid input")
		}
	}
	if got == nil || !strings.Contains(ref.Error(), reason) || got.Error() != ref.Error() {
		t.Fatalf("ixgo=%v ixgo2=%v", ref, got)
	}
	t.Log(got)
}

// These tests require rejection. Keep the raw rows in the rejected bucket
// even when the expected diagnostic is observed.
func TestReplayMissingSymbols(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct{ file, test, reason string }{
		{"context_test.go", "TestExternalLayoutASTDiagnostic", "invalid.go:5:51: undefined: missing"},
		{"bytecode_test.go", "TestBytecodeExportSourceCompileState", "main.Missing missing function body"},
		{"method_release_test.go", "TestNewInterpReleasesMethodsOnFailure", "main.Missing missing function body"},
		{"method_release_test.go", "TestNewInterpFailurePreservesBorrowedMethodSlots", "main.Missing missing function body"},
	} {
		inputs := scriptsFor(report, tc.file, tc.test, "main")
		if len(inputs) == 0 && os.Getenv("IXGO_SUITE") != "local" {
			continue
		}
		t.Run(tc.test, func(t *testing.T) {
			for _, src := range inputs {
				if tc.file != "context_test.go" && !strings.Contains(src, "func Missing()") {
					continue
				}
				checkSourceRejection(t, "invalid.go", src, tc.reason)
				return
			}
			t.Fatal("missing negative test input")
		})
	}
}

// Validate the actual compilation stage as well as the complete message.
func TestReplayLinkErrors(t *testing.T) {
	const duplicate = "duplicated definition of symbol pkg.v, from main and pkg"
	report := scanCorpus(t)
	for _, tc := range []struct{ file, test, want string }{
		{"interp_test.go", "TestLinknameError1", `main.go:6:1: //go:linkname only allowed in Go files that import "unsafe"`},
		{"interp_test.go", "TestLinknameError2", "main.go:7:1: //go:linkname must refer to declared function or variable"},
		{"interp_test.go", "TestLinknameError3", duplicate},
		{"instruction_test.go", "TestInstructionExclusiveLinknameInit", duplicate},
	} {
		src := scriptsFor(report, tc.file, tc.test, "main")
		if len(src) == 0 && os.Getenv("IXGO_SUITE") != "local" {
			continue
		}
		t.Run(tc.test, func(t *testing.T) {
			pkg := scriptsFor(report, tc.file, tc.test, "pkg")
			if len(src) != 1 || len(pkg) != 1 {
				t.Fatalf("main=%d pkg=%d", len(src), len(pkg))
			}
			// Check the supplier on its own before rejecting the consumer's
			// second initializer. Each invocation must start with a fresh v.
			if tc.want == duplicate {
				for _, s := range report.Scripts {
					if s.Source != pkg[0] {
						continue
					}
					r := replay(s, report)
					if r.Status != "match" || len(r.Calls) != 1 || !slices.Equal(r.Calls[0].Fast.Values, []string{"(int:100, int:101)"}) {
						t.Fatalf("supplier: %+v", r)
					}
				}
			}
			ctx := ixgo.NewContext(0)
			if err := ctx.AddImportFile("pkg", "pkg.go", pkg[0]); err != nil {
				t.Fatal(err)
			}
			_, ref := ctx.RunFile("main.go", src[0], nil)
			_, got := compiler.Compile("main.go", src[0], ixgo2.Bindings{"pkg": ixgo2.SourcePackage{"pkg.go": pkg[0]}})
			if ref == nil || got == nil || ref.Error() != tc.want || got.Error() != tc.want {
				t.Fatalf("ixgo=%v ixgo2=%v", ref, got)
			}
			t.Log(got)
		})
	}
}
