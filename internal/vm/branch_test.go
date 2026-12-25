package vm

import (
	"math"
	"testing"
)

func TestBranchLayouts(t *testing.T) {
	check := func(in Instruction, r []Value, w []Word, take bool) {
		t.Helper()
		code := []Instruction{in, {Op: Extension}, {Op: Extension}}
		n, m := 2, 2
		want := 1
		if take {
			want = 2
		}
		vpc := RunValues(code, r, 0, &n, nil, nil, nil, nil)
		wpc := RunWords(code, w, 0, &m, nil, nil, nil, nil)
		if vpc != want || wpc != want || n != 1 || m != 1 {
			t.Fatalf("%v with %v: want pc %d, got %d/%d, left %d/%d", in, r, want, vpc, wpc, n, m)
		}
	}
	for _, x := range []int{-32769, -32768, 0, 1, 32768} {
		for _, y := range []int{-32768, -1, 0, 32767} {
			for op, want := range map[ExecOpcode]bool{JumpIEq: x == y, JumpINe: x != y, JumpILt: x < y, JumpIGe: x >= y} {
				check(Instruction{Op: op, D: 2, B: 1}, []Value{Integer(x), Integer(y)}, []Word{IntWord(x), IntWord(y)}, want)
				imm := op - JumpIEq + JumpIEqImm
				check(Instruction{Op: imm, D: 2, B: uint16(y)}, []Value{Integer(x)}, []Word{IntWord(x)}, want)
			}
		}
	}
	values := []float64{math.NaN(), math.Inf(-1), math.Copysign(0, -1), 0, 1, math.Inf(1)}
	for _, x := range values {
		for _, y := range values {
			for op, want := range map[ExecOpcode]bool{JumpFEq: x == y, JumpFNe: x != y, JumpFLt: x < y, JumpFNotLt: !(x < y), JumpFLe: x <= y, JumpFNotLe: !(x <= y)} {
				check(Instruction{Op: op, D: 2, B: 1}, []Value{Number(x), Number(y)}, []Word{FloatWord(x), FloatWord(y)}, want)
			}
		}
	}
}
