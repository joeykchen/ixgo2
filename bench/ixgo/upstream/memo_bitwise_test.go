//go:build recursion

package upstream

import (
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func bitwiseTree(base, src string) receiverTree {
	return receiverTree{"Bitwise_" + base, src, []x.Value{x.Int(12), x.Uint64(7), x.Uint64(3)}}
}

func TestReplayBitwiseTree(t *testing.T) {
	eachReceiverWidth(t, "Bitwise", 11, func(base, src string) {
		t.Run(base, func(t *testing.T) {
			tc := bitwiseTree(base, src)
			for _, memo := range []bool{false, true} {
				budget := callLimit
				if memo {
					budget = 1000
				}
				ref, _ := tc.prepare(t, memo, budget)
				for _, loaded := range []bool{false, true} {
					checkReceiverBitwise(receiverComparison(t, src, base, "Number", ref, memo, loaded))
				}
			}
		})
	})
}

func bitwiseTrees(t testing.TB) []receiverTree {
	t.Helper()
	var cases []receiverTree
	eachReceiverWidth(t, "Bitwise", 11, func(base, src string) {
		if base == "int8" || base == "uint64" {
			cases = append(cases, bitwiseTree(base, src))
		}
	})
	return cases
}

func BenchmarkReplayBitwiseTree(b *testing.B) {
	for _, tc := range bitwiseTrees(b) {
		tc.benchmark(b)
	}
}
