//go:build recursion

package upstream

import (
	"math"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func mixedArgs(n int, sum int8, delta int) []x.Value {
	return []x.Value{x.Int(n), x.Int8(sum), x.Byte(2), x.Int64(math.MaxInt64 - 1), x.Int(delta)}
}
func mixedReceiver(t testing.TB) receiverTree {
	return treeFixture(t, "MixedAdditive", mixedArgs(12, 127, 7)...)
}

func TestReplayMixedState(t *testing.T) {
	tc := mixedReceiver(t)
	for _, memo := range []bool{false, true} {
		ref := loadStateReference(t, tc.src, memo)
		for _, loaded := range []bool{false, true} {
			check := receiverComparison(t, tc.src, "", "", ref, memo, loaded)
			for _, sum := range []int8{0, 127, -128, -9} {
				for _, delta := range []int{3, 7} {
					for n := range 10 {
						check("run", mixedArgs(n, sum, delta)...)
					}
				}
			}
		}
	}
	tc.prepare(t, true, 1000)
}

func BenchmarkReplayMixedState(b *testing.B) {
	mixedReceiver(b).benchmark(b)
}
