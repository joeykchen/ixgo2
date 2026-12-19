package upstream

import (
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func symbolSource(t *testing.T, file, test string) string {
	t.Helper()
	src := scriptsFor(scanCorpus(t), file, test, "main")
	if len(src) == 0 && os.Getenv("IXGO_SUITE") != "local" {
		t.Skip("fixture absent from this ixgo release")
	}
	if len(src) != 1 {
		t.Fatalf("%s: got %d sources", test, len(src))
	}
	return src[0]
}

func symbolProgram(t *testing.T, file, src string) *ixgo2.Program {
	t.Helper()
	files := map[string]string{file: src}
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	clear(files)
	return p
}

func compileSymbols(t *testing.T, file, src string) (*ixgo2.Program, *ixgo2.Instance) {
	t.Helper()
	p := symbolProgram(t, file, src)
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return p, i
}

func TestReplayNamedBindings(t *testing.T) {
	const file = "bindings.go"
	src := symbolSource(t, "context_test.go", "TestNamedBindingsIndependentOfMembers")
	ctx := ixgo.NewContext(0)
	pkg, err := ctx.LoadFile(file, src)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ixgo.NewInterp(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	pkg.Members = nil
	ctx.FileSet = token.NewFileSet()
	if err := ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	addr, ok := ref.GetVarAddr("offset")
	if !ok {
		t.Fatal("missing offset")
	}
	*addr.(*int) = 2
	c, ok := ref.GetConst("base")
	if !ok || constant.Val(c) != int64(40) {
		t.Fatal(c)
	}
	typ, ok := ref.GetType("number")
	if !ok || typ.String() != "int" {
		t.Fatal(typ)
	}
	fn, ok := ref.GetFunc("add")
	if !ok {
		t.Fatal("missing add")
	}
	one, err := ref.RunFunc("add", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []any{fn.(func(int) int)(0), one}
	if want[0] != 42 || want[1] != 43 {
		t.Fatal(want)
	}

	p, i := compileSymbols(t, file, src)
	addr, ok = i.GlobalAddr("offset")
	if !ok {
		t.Fatal("missing offset")
	}
	*addr.(*int) = 2
	if got, ok := p.Const("base"); !ok || constant.Val(got) != constant.Val(c) {
		t.Fatal(got)
	}
	if got, ok := p.Type("number"); !ok || got.String() != typ.String() {
		t.Fatal(got)
	}
	add, err := i.Bind("add")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		for n, expected := range want {
			got, err := invoke(add, budget, ixgo2.Int(n))
			if err != nil || got.Interface() != expected {
				t.Fatalf("budget=%d got=%v err=%v want=%v", budget, got, err, expected)
			}
		}
	}
}

// These scripts never call Add. Host lookup must also find methods of
// private types and equivalent declarations from a separate type checker.
func checkSymbolMethod(t *testing.T, ref *ixgo.Interp, file, src, name string, query *types.Func) {
	t.Helper()
	typ, ok := ref.GetType(name)
	if !ok {
		t.Fatal("missing", name)
	}
	v := reflect.New(typ).Elem()
	v.SetInt(40)
	p, i := compileSymbols(t, file, src)
	if got, ok := p.Type(name); !ok || got.String() != typ.String() {
		t.Fatalf("got %v, want %v", got, typ)
	}
	recv, err := i.Named(name, ixgo2.Int(40))
	if err != nil {
		t.Fatal(err)
	}
	var method ixgo2.Value
	var want any
	arg := reflect.ValueOf(2)
	if query == nil {
		want = v.MethodByName("Add").Call([]reflect.Value{arg})[0].Interface()
		method, err = i.BindMethod(recv.Interface(), "Add")
	} else {
		sig := reflect.TypeFor[func(int) int]()
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() {
				if ref.FindMethod(sig, query) == nil {
					t.Error("ixgo did not find Add")
				}
				if _, err := compiler.FindMethod(i, recv.Interface(), query); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		if t.Failed() {
			return
		}
		want = ref.FindMethod(sig, query)([]reflect.Value{v, arg})[0].Interface()
		method, err = compiler.FindMethod(i, recv.Interface(), query)
	}
	if err != nil || want != 42 {
		t.Fatalf("Add from ixgo: %v, ixgo2 error: %v", want, err)
	}
	for _, budget := range []int{limit, 1} {
		got, err := invoke(method.Func(), budget, ixgo2.Int(2))
		if err != nil || got.Interface() != want {
			t.Fatalf("budget %d got %v, err=%v, want %v", budget, got, err, want)
		}
	}
}

func TestReplayPrivateMethodType(t *testing.T) {
	const file = "private.go"
	src := symbolSource(t, "context_test.go", "TestGetTypeBindsReflectionOnlyPrivateMethod")
	ref, err := ixgo.NewContext(ixgo.DisableMemo|ixgo.SupportMultipleInterp).LoadInterp(file, src)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	checkSymbolMethod(t, ref, file, src, "hidden", nil)
}

func TestReplayEquivalentMethod(t *testing.T) {
	const file = "method.go"
	src := symbolSource(t, "context_test.go", "TestFindMethodResolvesEquivalentDeclaration")
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	pkg, err := ctx.LoadFile(file, src)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ixgo.NewInterp(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	m := pkg.Pkg.Scope().Lookup("T").Type().(*types.Named).Method(0)
	query := types.NewFunc(m.Pos(), m.Pkg(), m.Name(), m.Signature())
	checkSymbolMethod(t, ref, file, src, "T", query)
}

// Compare exact constants from the original source. This does not assert
// that ixgo2 serializes or loads ixgo bytecode.
func TestReplayConstantKinds(t *testing.T) {
	const file = "constant_kinds.go"
	src := symbolSource(t, "bytecode_test.go", "TestBytecodeGetConstFloatKind")
	ref, err := ixgo.NewContext(ixgo.DisableMemo|ixgo.EnableBytecodeDispatch).LoadInterp(file, src)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	p, _ := compileSymbols(t, file, src)
	checkConstantKinds(t, ref, p)
}

func checkConstantKinds(t *testing.T, ref *ixgo.Interp, p *ixgo2.Program) {
	t.Helper()
	for _, name := range []string{"Integer", "Float", "Typed", "Fraction"} {
		want, ok := ref.GetConst(name)
		if !ok {
			t.Fatal("missing", name)
		}
		got, ok := p.Const(name)
		if !ok || got.Kind() != want.Kind() || got.ExactString() != want.ExactString() {
			t.Fatalf("%s got %v, want %v", name, got, want)
		}
	}
}
