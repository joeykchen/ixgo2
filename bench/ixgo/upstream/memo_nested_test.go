//go:build recursion

package upstream

import (
	"math"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func nestedReceiver(t testing.TB) receiverTree {
	return treeFixture(t, "Float32AndNested", x.Int(12), x.Float32(1.25))
}

func TestReplayNestedState(t *testing.T) {
	tc := nestedReceiver(t)
	for _, memo := range []bool{false, true} {
		ref := loadStateReference(t, tc.src, memo)
		for _, loaded := range []bool{false, true} {
			check := receiverComparison(t, tc.src, "float32", "", ref, memo, loaded)
			for _, bits := range []uint32{0, 1, 1 << 31, 0x7fc00123, 0x7f800000, math.Float32bits(1.25)} {
				for n := range 9 {
					check("run", x.Int(n), x.Float32(math.Float32frombits(bits)))
				}
			}
		}
	}
	tc.prepare(t, true, 1000)
	eachReceiverWidth(t, "Affine", 4, func(base, src string) {
		t.Run(base, func(t *testing.T) {
			tc := affineReceiver(base, src, 2)
			ref, _ := tc.prepare(t, true, 1000)
			affineReceiver(base, src, -3).prepare(t, true, 1000)
			for _, loaded := range []bool{false, true} {
				checkReceiverAffine(receiverComparison(t, src, base, "", ref, true, loaded))
			}
		})
	})
}

func affineReceiver(base, src string, factor int) receiverTree {
	return receiverTree{"Affine_" + base, src, []x.Value{x.Int(12), x.Int(3), x.Int(factor)}}
}

func nestedTrees(t testing.TB) []receiverTree {
	cases := []receiverTree{nestedReceiver(t)}
	eachReceiverWidth(t, "Affine", 4, func(base, src string) {
		if base == "int8" || base == "int64" {
			cases = append(cases, affineReceiver(base, src, 2))
		}
		if base == "int8" {
			odd := affineReceiver(base, src, -3)
			odd.name += "_odd"
			cases = append(cases, odd)
		}
	})
	return cases
}

func BenchmarkReplayNestedState(b *testing.B) {
	for _, tc := range nestedTrees(b) {
		tc.benchmark(b)
	}
}
