package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayMethodFrameReuse(t *testing.T) {
	src := symbolSource(t, "context_test.go", "TestStackSingleArgMethodReusesCallerFrame")
	ctx := ixgo.NewContext(ixgo.DisableMemo | ixgo.SupportMultipleInterp)
	ctx.SetLeastCallForEnablePool(0)
	ref := loadContext(t, ctx, src)
	rt, ok := ref.GetType("T")
	if !ok {
		t.Fatal("missing T")
	}
	rv := reflect.New(rt).Elem()
	rv.SetInt(40)
	add, ok := reflectx.MethodByName(rt, "Add")
	if !ok {
		t.Fatal("missing Add")
	}

	_, i := compileSymbols(t, "main.go", src)
	v, err := i.Named("T", ixgo2.Int(40))
	if err != nil {
		t.Fatal(err)
	}
	m, err := i.BindMethod(v.Interface(), "Add")
	if err != nil {
		t.Fatal(err)
	}
	f := m.Func()
	for _, budget := range []int{limit, 1} {
		for _, n := range []int{2, 3} {
			want := add.Func.Call([]reflect.Value{rv, reflect.ValueOf(n)})[0].Interface()
			got, err := invoke(f, budget, ixgo2.Int(n))
			if err != nil || want != 40+n || got.Interface() != want {
				t.Fatalf("Add(%d): ixgo=%v ixgo2=%v, %v", n, want, got, err)
			}
		}
	}
}
