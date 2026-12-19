package upstream

import (
	"errors"
	"fmt"
	"go/ast"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"weak"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/tools/go/ssa"
)

const methodReleaseFile = "method_release_test.go"

func requireReleaseFixtures(t *testing.T) {
	t.Helper()
	if os.Getenv("IXGO_SUITE") == "pin" {
		t.Skip("release fixtures unavailable")
	}
}

func valueCaller(t *testing.T, recv reflect.Value) func() int {
	t.Helper()
	method, ok := reflectx.MethodByName(recv.Type(), "Value")
	if !ok {
		t.Fatal("missing Value")
	}
	return func() int { return int(method.Func.Call([]reflect.Value{recv})[0].Int()) }
}

func bindValue(t *testing.T, i *ixgo2.Instance, v ixgo2.Value) *ixgo2.Func {
	t.Helper()
	method, err := i.BindMethod(v.Interface(), "Value")
	if err != nil {
		t.Fatal(err)
	}
	return method.Func()
}

func assertValue(t *testing.T, fn *ixgo2.Func, budget, want int) {
	t.Helper()
	if got, e := invoke(fn, budget); e != nil || got.Int() != want {
		t.Fatalf("budget %d: got %v (%v), want %d", budget, got, e, want)
	}
}

func releaseInputs(t *testing.T) []string {
	body := fixtureBlock(t, methodReleaseFile, "TestUnsafeReleaseDetachesReflectedMethods")
	var template string
	var inputs []string
	for n := range ast.Preorder(body) {
		switch n := n.(type) {
		case *ast.ValueSpec:
			if n.Names[0].Name == "src" {
				template = fixtureString(t, n.Values[0])
			}
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "load" {
				num, err := strconv.Atoi(n.Args[0].(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				inputs = append(inputs, fmt.Sprintf(template, num))
			}
		}
	}
	if template == "" || len(inputs) != 2 {
		t.Fatal(inputs)
	}
	return inputs
}

func loadReferenceValue(t *testing.T, ctx *ixgo.Context, src string) (*ixgo.Interp, weak.Pointer[ssa.Program], func() int) {
	pkg, err := ctx.LoadFile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	i, err := ctx.NewInterp(pkg)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := i.RunFunc("New")
	if err != nil {
		t.Fatal(err)
	}
	return i, weak.Make(pkg.Prog), valueCaller(t, reflect.ValueOf(obj))
}

func loadBoundValue(t *testing.T, src string, budget int) (*ixgo2.Func, weak.Pointer[ixgo2.Instance], weak.Pointer[ixgo2.Program]) {
	p, i := compileSymbols(t, "main.go", src)
	create, err := i.Bind("New")
	if err != nil {
		t.Fatal(err)
	}
	v, err := invoke(create, budget)
	if err != nil {
		t.Fatal(err)
	}
	return bindValue(t, i, v), weak.Make(i), weak.Make(p)
}

// Keep both the old bound method and a second live interpreter reachable.
// ixgo invalidates stale reflected methods by panic; ixgo2 returns ErrReleased.
func TestReplayMethodLifetime(t *testing.T) {
	requireReleaseFixtures(t)
	src := releaseInputs(t)
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	live, _, current := loadReferenceValue(t, ctx, src[0])
	defer live.UnsafeRelease()
	old, p, stale := loadReferenceValue(t, ctx, src[1])
	oldValue := stale()
	w := weak.Make(old)
	old.UnsafeRelease()
	old.UnsafeRelease()
	checkCollected(t, w)
	checkCollected(t, p)
	currentValue := current()
	if oldValue != 2 || currentValue != 1 {
		t.Fatal(oldValue, currentValue)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("released upstream handle remained callable")
			}
		}()
		stale()
	}()
	for _, budget := range []int{limit, 1} {
		current, _, _ := loadBoundValue(t, src[0], budget)
		stale, w, p := loadBoundValue(t, src[1], budget)
		assertValue(t, stale, budget, oldValue)
		for range 2 {
			if err := stale.Release(); err != nil {
				t.Fatal(err)
			}
		}
		checkCollected(t, w)
		checkCollected(t, p)
		assertValue(t, current, budget, currentValue)
		if _, err := stale.Call(); !errors.Is(err, ixgo2.ErrReleased) {
			t.Fatal(err)
		}
	}
}

func TestReplayMethodAfterCompileError(t *testing.T) {
	requireReleaseFixtures(t)
	sources := scriptsFor(scanCorpus(t), methodReleaseFile, "TestNewInterpFailurePreservesBorrowedMethodSlots", "main")
	if len(sources) != 2 {
		t.Fatal(len(sources))
	}
	good, bad := sources[0], sources[1]
	if strings.Contains(good, "Missing") {
		good, bad = bad, good
	}
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	const file = "shared.go"
	ref, err := ctx.LoadInterp(file, good)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	typ, ok := ref.GetType("T")
	if !ok {
		t.Fatal("missing T")
	}
	reference := valueCaller(t, reflect.Zero(typ))
	_, i := compileSymbols(t, file, good)
	recv, err := i.Named("T", ixgo2.Int(0))
	if err != nil {
		t.Fatal(err)
	}
	method := bindValue(t, i, recv)
	check := func() {
		t.Helper()
		want := reference()
		if want != 42 {
			t.Fatal(want)
		}
		for _, budget := range []int{limit, 1} {
			assertValue(t, method, budget, want)
		}
	}
	// The public contract is that a failed compilation cannot invalidate
	// an existing handle. ixgo's private slot counts are not compared.
	check()
	_, rErr := ctx.LoadInterp(file, bad)
	_, xErr := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{file: bad}, nil)
	if rErr == nil || xErr == nil || rErr.Error() != xErr.Error() {
		t.Fatal(rErr, xErr)
	}
	check()
}
