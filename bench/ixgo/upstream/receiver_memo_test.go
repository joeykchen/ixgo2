package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The source contains only methods. Invoke them through both host bridges.
// Plan membership and exclusion of impure call chains have separate VM tests.
func TestReplayReceiverMemo(t *testing.T) {
	src := symbolSource(t, "memo/check_test.go", "TestReceiverMemoNeedsRecursiveGraph")
	ref := loadContext(t, ixgo.NewContext(ixgo.DisableMemo|ixgo.SupportMultipleInterp), src)
	rt, ok := ref.GetType("T")
	if !ok {
		t.Fatal("missing receiver")
	}
	rv := reflect.New(rt).Elem()
	for _, enable := range []bool{false, true} {
		p, err := (compiler.Options{Memoize: enable, ExposeMethods: true}).CompileFiles(map[string]string{"main.go": src}, nil)
		if err != nil {
			t.Fatal(err)
		}
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		r, err := i.Named("T", x.Record())
		if err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{"Next", "Chain", "Wrap", "Rec", "Help", "A", "B"} {
			f, ok := reflectx.MethodByName(rt, method)
			if !ok {
				t.Fatal(method)
			}
			handle, err := i.BindMethod(r.Interface(), method)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{0, 1, 5, 9} {
				want := f.Func.Call([]reflect.Value{rv, reflect.ValueOf(n)})[0].Interface()
				for _, budget := range []int{limit, 1} {
					v, e := invoke(handle.Func(), budget, x.Int(n))
					if e != nil || v.Interface() != want {
						t.Fatalf("memo=%v %s(%d) budget=%d: got %v %v want %v", enable, method, n, budget, v, e, want)
					}
				}
			}
		}
	}
}
