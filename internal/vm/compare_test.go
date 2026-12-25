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

func TestComparisonLayouts(t *testing.T) {
	check := func(op ExecOpcode, x, y Value, a, b Word, want bool) {
		t.Helper()
		code := []Instruction{{Op: op, B: 1}}
		n := 1
		r := []Value{x, y}
		RunValues(code, r, 0, &n, nil, nil, nil, nil)
		if r[0] != Boolean(want) {
			t.Fatalf("%v(%v,%v): got %+v, want %t", op, x, y, r[0], want)
		}
		if !op.Scalar() {
			return
		}
		w := []Word{a, b}
		n = 1
		RunWords(code, w, 0, &n, nil, nil, nil, nil)
		if w[0] != BoolWord(want) || EvalLeaf(code, 0, []Word{a, b}) != BoolWord(want) {
			t.Fatalf("%v(%v,%v): scalar or leaf disagrees with %t", op, x, y, want)
		}
	}
	for _, x := range []int{-1, 0, 1} {
		for op, want := range map[ExecOpcode]bool{IEq: x == 0, INe: x != 0, ILt: x < 0, ILe: x <= 0, IGt: x > 0, IGe: x >= 0} {
			check(op, Integer(x), Integer(0), IntWord(x), 0, want)
		}
		for op, want := range map[ExecOpcode]bool{BEq: x != 0, BNe: x == 0} {
			check(op, Boolean(x != 0), Boolean(true), BoolWord(x != 0), 1, want)
		}
	}
	for _, x := range []float64{math.NaN(), math.Copysign(0, -1), -1, 1} {
		for op, want := range map[ExecOpcode]bool{FEq: x == 0, FNe: x != 0, FLt: x < 0, FLe: x <= 0, FGt: x > 0, FGe: x >= 0} {
			check(op, Number(x), Number(0), FloatWord(x), 0, want)
		}
	}
	for _, x := range []string{"", "a", "ab"} {
		for op, want := range map[ExecOpcode]bool{SEq: x == "a", SNe: x != "a", SLt: x < "a", SLe: x <= "a", SGt: x > "a", SGe: x >= "a"} {
			check(op, Str(x), Str("a"), 0, 0, want)
		}
	}
}
