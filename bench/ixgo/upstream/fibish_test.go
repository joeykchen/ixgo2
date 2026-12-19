package upstream

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Replay the typed input range from TestInterpreterMemo. The reference
// adds the same helper as upstream. ixgo2 keeps it in a separate file.
func TestReplayFibish(t *testing.T) {
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("set IXGO_TEST_ROOT to select the fibish fixtures")
	}
	for _, name := range []string{"fibish", "fibish_closure", "fibish_float32", "fibish_float64"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, "testdata", "fibish", name+".go"))
			if err != nil {
				t.Fatal(err)
			}
			entry, bridge := "f", ""
			arg := x.Int
			switch name {
			case "fibish_closure":
				entry = "runMemoInput"
				bridge = "\nfunc runMemoInput(n int) (int, int) { return f(n, f) }\n"
			case "fibish_float32":
				arg = func(n int) x.Value { return x.Float32(float32(n)) }
			case "fibish_float64":
				arg = func(n int) x.Value { return x.Float(float64(n)) }
			}
			load := func(t *testing.T, src string) *ixgo.Interp { return loadReference(t, src+bridge) }
			base := loadContext(t, ixgo.NewContext(ixgo.SupportMultipleInterp|ixgo.DisableMemo), string(data)+bridge)
			files := map[string]string{"main.go": string(data)}
			if bridge != "" {
				files["arguments.go"] = "package main\n" + bridge
			}
			prog, err := (compiler.Options{Memoize: true}).CompileFiles(files, nil)
			if err != nil {
				t.Fatal(err)
			}
			compareWithReference(t, string(data), bridge, load, func(p instructionPair) {
				i, err := prog.New()
				if err != nil {
					t.Fatal(err)
				}
				fast := p
				fast.vm = i
				for n := 0; n <= 20; n++ {
					input := arg(n)
					a := p.run(entry, input.Interface())
					b, err := base.RunFunc(entry, input.Interface())
					got := p.call(entry, input).Interface()
					memo := fast.call(entry, input).Interface()
					if !reflect.DeepEqual(got, memo) {
						t.Fatalf("n=%d budget=%d ordinary=%v cached=%v", n, p.budget, got, memo)
					}
					if err != nil || !reflect.DeepEqual(a, b) || !reflect.DeepEqual(got, []any(a.(ixgo.Tuple))) {
						t.Fatalf("n=%d budget=%d ixgo=%v baseline=%v %v ixgo2=%v", n, p.budget, a, b, err, got)
					}
				}
				// TestInterpreterMemoInput40 gives typed expected values. Limit
				// the large input to the cached path in the regular test run.
				want := []any{arg(39088169).Interface(), arg(126491972).Interface()}
				if got := fast.call(entry, arg(40)).Interface(); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s input 40 got %v want %v", name, got, want)
				}
			})
		})
	}
}
