package vm

import (
	"math"
	"testing"
)

// Compare every suspension point against the instruction-at-a-time path,
// including both guard exits, signed zero and unordered comparisons.
func TestFloatLoopBudget(t *testing.T) {
	code := []Instruction{
		{Op: FMul, D: 0, A: 0, B: 1},
		{Op: FSub, D: 2, A: 2, B: 3},
		{Op: JumpFLt, A: 4, B: 2, D: 4},
		{Op: JumpFNotLt, A: 2, B: 5, D: 5},
		{Op: FNeg, D: 3, A: 3},
		{Op: FDiv, D: 6, A: 2, B: 1},
		{Op: FAdd, D: 7, A: 7, B: 6},
		{Op: Next, A: 8, B: 9},
		{Op: Extension},
	}
	checkFloatLoop(t, code, 0)
	code[0] = Instruction{Op: I2F, D: 2, A: 8}
	checkFloatLoop(t, code, -5)
	// A taken branch may select a path that writes both a temporary
	// and a copied value. Sweep every budget through both paths.
	checkFloatLoop(t, []Instruction{
		{Op: I2F, D: 2, A: 8},
		{Op: FMul, D: 6, A: 2, B: 1},
		{Op: FAdd, D: 7, A: 6, B: 3},
		{Op: FAdd, D: 0, A: 0, B: 7},
		{Op: JumpFNotLt, D: 7, A: 4, B: 0},
		{Op: FNeg, D: 6, A: 7},
		{Op: CopyFloat, D: 3, A: 6},
		{}, {Op: Extension},
	}, 12)
}

func checkFloatLoop(t *testing.T, code []Instruction, count int) {
	t.Helper()
	const n = 36
	for _, next := range []Instruction{{Op: Next, A: 8, B: 9}, {Op: NextImm, A: 8, B: n}} {
		code[7] = next
		for _, delta := range []float64{0, 1, -1, 40, math.NaN(), math.Inf(1)} {
			start := [10]Value{
				Number(math.Copysign(0, -1)), Number(2), Number(0), Number(delta),
				Number(14), Number(-14), Str("old"), Number(0), Integer(count), Integer(n),
			}
			for budget := 1; budget <= 300; budget++ {
				want, got := start, start
				wc, gc := budget, budget
				wp := RunValues(code, want[:], 0, &wc, nil, nil, nil, nil)
				gp, rejected := 0, 0
				if FloatCandidate(code, 0, 7, gc, rejected) {
					gp, gc = FloatLoop(code, got[:], 0, 7, gc, count, n, &rejected)
				}
				if delta == 0 && budget >= floatLoopBudget && gc == budget {
					t.Fatal("straight-line path never ran")
				}
				gp = RunValueFrame(code, got[:], gp, &gc, nil, nil, nil, nil, &rejected)
				var words [10]Word
				for j, v := range start {
					words[j] = FloatWord(v.F)
				}
				words[8], words[9] = IntWord(count), IntWord(n)
				left := budget
				pc := RunWords(code, words[:], 0, &left, nil, nil, nil, nil)
				if gp != wp || gc != wc || pc != wp || left != wc {
					t.Fatalf("step %v, budget %d: slot %d/%d, word %d/%d, want %d/%d", delta, budget, gp, gc, pc, left, wp, wc)
				}
				for j, v := range want {
					w := FloatWord(v.F)
					if v.Kind == IntKind {
						w = IntWord(v.I)
					}
					sameBits := FloatWord(got[j].F) == FloatWord(v.F)
					got[j].F, v.F = 0, 0
					if !sameBits || got[j] != v || words[j] != w {
						t.Fatalf("step %v, budget %d: register %d differs", delta, budget, j)
					}
				}
			}
		}
	}
}

func TestFloatLoopFallback(t *testing.T) {
	add := Instruction{Op: FAdd, D: 0, A: 0, B: 1}
	for _, bad := range []Instruction{
		{Op: Host}, {Op: IDiv}, {Op: JumpFNotLt, D: 0},
		{Op: FMul, D: 2}, {Op: FMul, D: 3}, {Op: FDiv, A: 2},
		{Op: I2F, A: 3}, {Op: I2F, A: 2, D: 2}, {Op: I2F, A: 2, D: 3},
	} {
		code := []Instruction{add, bad, {Op: Next, A: 2, B: 3}}
		r := [4]Word{FloatWord(1), FloatWord(3), 0, 100}
		before := r
		rejected := 0
		pc, left := FloatLoop(code, r[:], 0, 2, 100, 0, 100, &rejected)
		if pc != 0 || left != 100 || r != before || FloatCandidate(code, 0, 2, left, rejected) {
			t.Fatalf("%v: pc=%d budget=%d registers=%v rejected=%d", bad, pc, left, r, rejected)
		}
	}
}
