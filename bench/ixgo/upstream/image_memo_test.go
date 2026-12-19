//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The upstream test examines private plans too. Compare the original
// programs' public results here, including mutable pointer receivers.
func TestReplayLoadedMemo(t *testing.T) {
	const file = "memo_roundtrip.go"
	const mode = ixgo.EnableBytecodeDispatch
	inputs := scriptsFor(scanCorpus(t), "bytecode_test.go", "TestBytecodeMemoRoundTrip", "main")
	if len(inputs) != 7 {
		t.Fatalf("expected 7 memo inputs, got %d", len(inputs))
	}
	for _, src := range inputs {
		t.Run(scriptID(src), func(t *testing.T) {
			wire, _ := exportSource(t, file, src, mode)
			for _, enable := range []bool{false, true} {
				p, err := (compiler.Options{Memoize: enable}).CompileFiles(map[string]string{file: src}, nil)
				if err != nil {
					t.Fatal(err)
				}
				q := cachedProgram(t, p)
				for _, budget := range []int{limit, 1} {
					pair := loadedPair(t, wire, mode, q, budget)
					for n := 0; n <= 14; n++ {
						want := pair.run("Run", n)
						got := pair.call("Run", x.Int(n)).Interface()
						if got != want {
							t.Fatalf("memo=%v budget=%d n=%d got %v want %v", enable, budget, n, got, want)
						}
					}
				}
			}
		})
	}
}
