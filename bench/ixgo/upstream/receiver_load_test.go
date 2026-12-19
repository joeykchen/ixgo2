package upstream

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

var receiverLoad = loadBenchmark{"memo/memo_test.go", "BenchmarkReceiverMemoLoad", []int{50, 200, 400}, receiverLoadProbe}

func receiverLoadProbe(size int) string {
	var probe strings.Builder
	probe.WriteString("package main\nfunc Probe()int{var s S\n")
	for i := range size {
		fmt.Fprintf(&probe, "if s.M%d(1)!=%d {return -%d}\n", i, i+1, i+1)
	}
	probe.WriteString("return s.V\n}")
	return probe.String()
}

func loadInstance(t testing.TB, src string, opts compiler.Options) *x.Instance {
	p, err := opts.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestReplayReceiverLoad(t *testing.T) {
	receiverLoad.inputs(t, func(size int, src string) {
		// Release the reference method slots before loading the next size.
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			ref := loadContext(t, ixgo.NewContext(ixgo.SupportMultipleInterp|ixgo.DisableMemo), src)
			rt, ok := ref.GetType("S")
			if !ok {
				t.Fatal("missing type S")
			}
			for _, memo := range []bool{false, true} {
				rv := reflect.New(rt)
				i := loadInstance(t, src, compiler.Options{Memoize: memo, ExposeMethods: true})
				v, err := i.Named("*S", x.Record(x.Int(0)))
				if err != nil {
					t.Fatal(err)
				}
				for j := range size {
					name := fmt.Sprintf("M%d", j)
					m, ok := reflectx.MethodByName(rv.Type(), name)
					if !ok {
						t.Fatal("missing method", name)
					}
					want := m.Func.Call([]reflect.Value{rv, reflect.ValueOf(1)})[0].Interface()
					f, err := i.BindMethod(v.Interface(), name)
					if err != nil {
						t.Fatal(err)
					}
					got, e := invoke(f.Func(), 1, x.Int(1))
					if e != nil || want != j+1 || got.Interface() != want {
						t.Fatalf("memo=%v %s got %v %v want %v", memo, name, got, e, want)
					}
				}
			}
		})
	})
}

// Compare with BenchmarkReceiverMemoLoad in the ixgo memo package.
func BenchmarkReplayReceiverLoad(b *testing.B) {
	receiverLoad.inputs(b, func(size int, src string) {
		for _, memo := range []bool{false, true} {
			b.Run(fmt.Sprintf("methods_%d/memo_%v", size, memo), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					loadInstance(b, src, compiler.Options{Memoize: memo})
				}
			})
		}
	})
}
