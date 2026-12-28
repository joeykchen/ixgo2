package vm

import (
	"encoding/binary"
	"testing"
)

// Compare register-only word execution with RunValues.
func runWords(code []Instruction, r []Word, pc int, budget *int) int {
	return RunWordFrame(code, r, pc, budget, nil, nil, nil, nil, nil)
}

func TestCommonBytecode(t *testing.T) {
	if size := binary.Size(Instruction{}); size != 8 {
		t.Fatalf("instruction size %d", size)
	}
	// Discard stale references before a host borrows the register.
	code := []Instruction{
		{Op: IAdd, D: 2, A: 0, B: 1},
		{Op: I2F, D: 3, A: 2},
		{Op: FMul, D: 3, A: 3, B: 3},
		{Op: IGt, D: 2, A: 0, B: 1},
		{Op: Extension},
	}
	r := []Value{Integer(5), Integer(3), Str("old"), {X: []int{1}}}
	left := 10
	pc := RunValues(code, r, 0, &left)
	if pc != 4 || left != 6 {
		t.Fatalf("extension at %d with budget %d", pc, left)
	}
	if r[2] != Boolean(true) || r[3] != Number(64) {
		t.Fatalf("registers %#v", r)
	}
}

func TestVariadicAdapter(t *testing.T) {
	invoke, scalar := Adapt(func(v ...int) int {
		if v == nil {
			return -1
		}
		if len(v) > 0 {
			v[0]++
		}
		return len(v)
	})
	if invoke == nil || scalar.Valid() {
		t.Fatal("variadic arguments require a value frame")
	}
	data := []int{41}
	for n, arg := range []any{nil, data[:0], data} {
		r := []Value{{X: arg}}
		invoke(r, 0, 0, 0)
		if r[0] != Integer(n-1) {
			t.Fatalf("argument %#v gave %v", arg, r[0])
		}
	}
	if data[0] != 42 {
		t.Fatal("lost spread argument backing array")
	}
}

// The first branch skips an update. Resuming with a one-instruction
// budget must charge the two copies separately even with a fusion hint.
func TestResumeBranchAndCopy(t *testing.T) {
	code := []Instruction{
		{Op: True, A: 0, D: 2},
		{Op: IAdd, D: 1, A: 1, B: 2},
		{Op: ISub, D: 3, A: 1, B: 2},
		{Op: CopyInt, D: 1, A: 3, B: 3},
		{Op: CopyInt, D: 1, A: 2},
		{Op: Extension},
	}
	for _, cond := range []bool{false, true} {
		expected := []int{1, 2, 3, 4, 5}
		difference := 8
		if cond {
			expected = expected[1:]
			difference = 5
		}
		for _, step := range []int{1, 10} {
			r := []Value{Boolean(cond), Integer(8), Integer(3), Str("stale")}
			w := []Word{BoolWord(cond), IntWord(8), IntWord(3), 0}
			pc := 0
			for i := 0; i < len(expected); i += step {
				n := min(step, len(expected)-i)
				left, other := step, step
				a := RunValues(code, r, pc, &left)
				b := runWords(code, w, pc, &other)
				if a != expected[i+n-1] || a != b || left != step-n || other != left {
					t.Fatalf("condition=%t start=%d budget=%d pc=%d/%d left=%d/%d", cond, pc, step, a, b, left, other)
				}
				if a == 4 && (r[1].I != difference || w[1].Int() != difference) {
					t.Fatal("second copy ran before resume")
				}
				pc = a
			}
			if r[3] != Integer(difference) || w[3].Int() != difference || r[1].I != 3 || w[1].Int() != 3 {
				t.Fatal(r, w)
			}
		}
	}
}

func TestCopyAndMove(t *testing.T) {
	src := Value{I: 3, data: boolBit, X: "source"}
	for _, tc := range []struct {
		op   ExecOpcode
		want Value
	}{
		{CopyInt, Integer(3)}, {CopyFloat, Number(1.5)}, {CopyBool, Boolean(true)}, {Move, src},
	} {
		r := []Value{src, Str("old"), Str("other")}
		if tc.op == CopyFloat {
			r[0] = Number(1.5)
			r[0].X = "stale"
		}
		code := []Instruction{{Op: tc.op, D: 1}, {Op: Move, D: 2, A: 1}, {Op: Extension}}
		left := 3
		pc := RunValues(code, r, 0, &left)
		if pc != 2 || left != 1 || r[1] != tc.want || r[2] != tc.want {
			t.Fatalf("op=%v pc=%d left=%d registers=%v", tc.op, pc, left, r)
		}
	}
}

func TestCopyBackReferences(t *testing.T) {
	code := []Instruction{{Op: CopyInt, D: 1}, {Op: CopyInt, A: 1}}
	PlanCopies(code)
	for _, src := range []Value{Integer(42), {data: uint64(IntKind), I: 42, X: new(int)}, {data: uint64(IntKind), I: 42, X: "old"}} {
		r := []Value{src, Str("old")}
		left := 2
		RunValues(code, r, 0, &left)
		if left != 0 || r[0] != Integer(42) || r[1] != Integer(42) {
			t.Fatalf("source %v: %v", src, r)
		}
	}
}

// Exhaust all alias patterns, including entry at the second copy and
// suspension after the first. Copies of different widths never combine.
func TestCopyPairs(t *testing.T) {
	type state struct {
		slots    [3]Value
		words    [3]Word
		pc, left int
	}
	run := func(code []Instruction, pc, left int) state {
		s := state{words: [3]Word{1, 2, 3}}
		for i := range s.slots {
			s.slots[i] = Value{I: i, X: i}
			if i == 0 {
				s.slots[i].data = boolBit
			}
			if code[0].Op == CopyFloat {
				s.slots[i] = Number(float64(7 - i))
				s.slots[i].X = i
			}
		}
		s.left = left
		s.pc = RunValues(code, s.slots[:], pc, &s.left)
		if code[0].Op != Move && code[1].Op != Move {
			end := runWords(code, s.words[:], pc, &left)
			if end != s.pc || left != s.left {
				t.Fatal(code, end, left, s)
			}
		}
		return s
	}
	for a := Move; a <= CopyBool; a++ {
		for b := Move; b <= CopyBool; b++ {
			for n := range uint16(81) {
				plain := [2]Instruction{{Op: a, D: n % 3, A: n / 3 % 3}, {Op: b, D: n / 9 % 3, A: n / 27}}
				fused := plain
				PlanCopies(fused[:])
				if a != b && fused[0].B != 0 {
					t.Fatal(fused)
				}
				for start := range 2 {
					for left := 1; left <= 3; left++ {
						if run(plain[:], start, left) != run(fused[:], start, left) {
							t.Fatal(plain, fused, start, left)
						}
					}
				}
			}
		}
	}
}

func BenchmarkRunWordsCopyPairs(b *testing.B) {
	code := make([]Instruction, 0, 64)
	for i := range 32 {
		code = append(code, Instruction{Op: CopyInt, D: uint16(i % 8), A: uint16((i + 1) % 8), B: uint16((i + 2) % 8)})
	}
	code = append(code, Instruction{Op: Extension})
	regs := make([]Word, 8)
	b.ReportAllocs()
	for b.Loop() {
		left := 64
		runWords(code, regs, 0, &left)
	}
}

func TestRunWordsCopyPairParity(t *testing.T) {
	code := []Instruction{
		{Op: CopyInt, D: 0, A: 1, B: 3},
		{Op: CopyFloat, D: 2, A: 3, B: 0},
		{Op: CopyBool, D: 1, A: 0, B: 2},
		{Op: Extension},
	}
	words := []Word{IntWord(1), IntWord(2), FloatWord(3.5), BoolWord(true)}
	values := []Value{Integer(1), Integer(2), Number(3.5), Boolean(true)}
	wleft, vleft := 16, 16
	runWords(code, words, 0, &wleft)
	RunValues(code, values, 0, &vleft)
	if wleft != vleft {
		t.Fatalf("budget mismatch %d %d", wleft, vleft)
	}
	if words[0] != FloatWord(3.5) || words[1] != IntWord(2) ||
		words[2] != FloatWord(3.5) || words[3] != BoolWord(true) {
		t.Fatalf("word copy results %v", words)
	}
	_ = values

}
