package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// No script code mentions the promoted method. Both lookups happen in
// the host after New returns, without adding a helper to the package.
func TestReplayReflectionOnlyGenericMethod(t *testing.T) {
	src := symbolSource(t, "context_test.go", "TestCompilerBindsReflectionOnlyGenericMethod")
	const file = "reflect_identity.go"
	ref, err := ixgo.NewContext(ixgo.DisableMemo|ixgo.SupportMultipleInterp).LoadInterp(file, src)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	v, err := ref.RunFunc("New")
	if err != nil {
		t.Fatal(err)
	}
	rv := reflect.ValueOf(v)
	method, ok := reflectx.MethodByName(rv.Type(), "Add")
	if !ok {
		t.Fatalf("missing promoted Add on %v", rv.Type())
	}
	want := method.Func.Call([]reflect.Value{rv, reflect.ValueOf(2)})[0].Interface()
	if want != 42 {
		t.Fatalf("ixgo got %#v", want)
	}

	_, i := compileSymbols(t, file, src)
	f, err := i.Bind("New")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		v, err := invoke(f, budget)
		if err != nil {
			t.Fatal(err)
		}
		m, err := i.BindMethod(v.Interface(), "Add")
		if err != nil {
			t.Fatal(err)
		}
		got, err := invoke(m.Func(), budget, ixgo2.Int(2))
		if err != nil || got.Interface() != want {
			t.Fatalf("budget %d: got %#v, %v, want %#v", budget, got.Interface(), err, want)
		}
	}
}
