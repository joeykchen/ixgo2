//go:build instruction

package upstream

import (
	"go/ast"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/tools/go/ssa"
)

// The reference consumes a compiler, even on failure. ixgo2 has a
// one-shot Compile operation, so compare the visible outcome: no partial
// program on error, with earlier programs still callable and reloadable.
func TestReplayLoadedCompilerLifetime(t *testing.T) {
	const file = "lifetime.go"
	const test = "TestCompilerSingleUseAndCleanup"
	src := symbolSource(t, "context_test.go", test)
	loop := fixtureBlock(t, "context_test.go", test).List[0].(*ast.RangeStmt)
	suffix := fixtureString(t, loop.Body.List[2].(*ast.IfStmt).Body.List[0].(*ast.AssignStmt).Rhs[0])
	var saved *x.Program
	var original *ixgo.Interp
	for _, code := range []string{src, src + suffix} {
		ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
		pkg, err := ctx.LoadFile(file, code)
		if err != nil {
			t.Fatal(err)
		}
		maker := reflect.ValueOf(ctx).MethodByName("NewCompiler")
		if !maker.IsValid() {
			t.Fatal("missing NewCompiler")
		}
		value := maker.Call([]reflect.Value{reflect.ValueOf(pkg)})[0]
		refCompiler := value.Interface().(interface {
			NewInterp() (*ixgo.Interp, error)
			GetSymbol(string) (ssa.Member, bool)
		})
		ref, refErr := refCompiler.NewInterp()
		if ref == nil {
			t.Fatal("missing first reference", refErr)
		}
		t.Cleanup(ref.UnsafeRelease)
		if next, err := refCompiler.NewInterp(); next != nil || err == nil {
			t.Fatal("accepted compiler reuse")
		}
		// CompileInto's second argument uses a reference-only type.
		into := value.MethodByName("CompileInto")
		if ret := into.Call([]reflect.Value{reflect.ValueOf(ref), reflect.Zero(into.Type().In(1))}); ret[0].IsNil() {
			t.Fatal("CompileInto accepted compiler reuse")
		}
		if f, ok := refCompiler.GetSymbol("F"); !ok || f != pkg.Func("F") {
			t.Fatal("lost source symbol")
		}
		prog, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{file: code}, nil)
		if code == src {
			if err != nil || refErr != nil {
				t.Fatal(err, refErr)
			}
			original, saved = ref, prog
			continue
		}
		if prog != nil || refErr == nil || err == nil || !strings.Contains(refErr.Error(), "main.Missing missing function body") || refErr.Error() != err.Error() {
			t.Fatal(prog, refErr, err)
		}
		if _, ok := ref.GetFunc("F"); ok {
			t.Fatal("published partial function")
		}
		if _, ok := ref.GetConst("C"); ok {
			t.Fatal("published partial constant")
		}
		if _, ok := ref.GetType("T"); ok {
			t.Fatal("published partial type")
		}
		if _, ok := ref.GetVarAddr("V"); ok {
			t.Fatal("published partial variable")
		}
	}
	for _, p := range []*x.Program{saved, cachedProgram(t, saved)} {
		for _, name := range []string{"V", "C", "T", "F"} {
			if _, ok := p.GetSymbol(name); !ok {
				t.Fatal("lost previous symbol", name)
			}
		}
		for _, budget := range []int{limit, 1} {
			pair := instructionPair{t, original, matrixInstance(t, p), budget}
			pair.checkLoadedInt("F", 1)
		}
	}
}
