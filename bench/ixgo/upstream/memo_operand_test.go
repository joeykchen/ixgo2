//go:build recursion

package upstream

import (
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func operandReceiver(t testing.TB) receiverTree {
	return treeFixture(t, "AffinePointerOperand", x.Int(12), x.Int(7), x.Int(129))
}

func TestReplayPointerOperand(t *testing.T) {
	tc := operandReceiver(t)
	for _, memo := range []bool{false, true} {
		ref := loadStateReference(t, tc.src, memo)
		for _, loaded := range []bool{false, true} {
			check := receiverComparison(t, tc.src, "int16", "Number", ref, memo, loaded)
			for _, initial := range []int{0, 7, 32767} {
				for _, factor := range []int{0, -3, 129} {
					check("run", x.Int(9), x.Int(initial), x.Int(factor))
				}
			}
		}
	}
	tc.prepare(t, true, 1000)
}

func BenchmarkReplayPointerOperand(b *testing.B) {
	operandReceiver(b).benchmark(b)
}
