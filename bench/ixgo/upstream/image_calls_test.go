//go:build instruction

package upstream

import (
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedRoundTrip(t *testing.T) {
	inputs := scriptsFor(scanCorpus(t), "bytecode_test.go", "TestBytecodeRoundTrip", "main")
	if len(inputs) != 3 {
		t.Fatalf("expected three scripts, got %d", len(inputs))
	}
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	for _, src := range inputs {
		data, _ := exportSource(t, "roundtrip.go", src, mode)
		orig, err := compiler.Compile("roundtrip.go", src, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, budget := range []int{limit, 1} {
			pair := loadedPair(t, data, mode, cachedProgram(t, orig), budget)
			switch {
			case strings.Contains(src, "func pairLoop("):
				if got := pair.call("pairLoop", x.Int(1000)).Int(); got != 1000000 || got != pair.run("pairLoop", 1000) {
					t.Fatal(got)
				}
				v := pair.call("fibish", x.Int(20)).Results()
				if len(v) != 2 || v[0].Int() != 2584 || v[1].Int() != 8362 || !reflect.DeepEqual(pair.run("fibish", 20), ixgo.Tuple{2584, 8362}) {
					t.Fatal(v)
				}
			case strings.Contains(src, "func closure("):
				for _, name := range []string{"closure", "interfaceCall", "deferred", "recovered", "goroutine"} {
					if got := pair.call(name).Int(); got != 42 || got != pair.run(name) {
						t.Fatal(name, got)
					}
				}
			default:
				if got := pair.call("Run").Int(); got != 42 || got != pair.run("Run") {
					t.Fatal(got)
				}
			}
		}
	}
}
