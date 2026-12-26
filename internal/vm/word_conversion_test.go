package vm

import "testing"

// Compare a batch to stepping each instruction separately. Either operand
// or the result may share the conversion destination.
func TestWordConversionAliases(t *testing.T) {
	for _, op := range []ExecOpcode{FAdd, FSub, FMul, FDiv} {
		for n := range uint16(81) {
			code := []Instruction{
				{Op: I2F, D: n % 3, A: 3},
				{Op: op, D: n / 3 % 3, A: n / 9 % 3, B: n / 27},
			}
			got := [4]Word{FloatWord(0), FloatWord(-2), FloatWord(1.25), IntWord(-9)}
			want := got
			for i := range code {
				one := 1
				if pc := RunWords(code, want[:], i, &one, nil, nil, nil, nil); pc != i+1 || one != 0 {
					t.Fatalf("step %d: pc=%d left=%d", i, pc, one)
				}
			}
			left := 3
			if pc := RunWords(code, got[:], 0, &left, nil, nil, nil, nil); pc != 2 || left != 1 || got != want {
				t.Fatalf("%v: pc=%d left=%d got=%v want=%v", code, pc, left, got, want)
			}
		}
	}
}

func TestWordConversionHostBoundary(t *testing.T) {
	code := []Instruction{
		{Op: I2F, D: 0, A: 0},
		{Op: FSub, D: 1, A: 1, B: 0},
		{Op: Host, D: 0, A: 1},
		{Op: Zero, D: 1},
	}
	for _, tc := range []struct {
		budget, pc, calls int
		x, y              float64
	}{
		{1, 1, 0, 3, 8},
		{2, 2, 0, 3, 5},
		{3, 3, 1, 8, 5},
		{5, 3, 1, 8, 5},
	} {
		var stop Interrupt
		calls := 0
		sites := []NativeCall{{}, {X: 1, Y: 0, Scalar: BindWord(func(x, y float64) float64 {
			calls++
			stop.Stop()
			return x + y
		})}}
		r := []Word{IntWord(3), FloatWord(8)}
		left, fault := tc.budget, 0
		pc := RunWords(code, r, 0, &left, &fault, nil, sites, &Poll{Abort: &stop})
		if pc != tc.pc || left != 0 || calls != tc.calls || fault != 3*tc.calls || r[0].Float() != tc.x || r[1].Float() != tc.y {
			t.Fatalf("budget=%d: pc=%d left=%d calls=%d fault=%d regs=%v", tc.budget, pc, left, calls, fault, r)
		}
	}
	r := []Word{IntWord(3), FloatWord(8)}
	left, fault := 5, 0
	sites := make([]NativeCall, 2)
	if pc := RunWords(code, r, 0, &left, &fault, nil, sites, nil); pc != 2 || left != 3 || r[1].Float() != 5 {
		t.Fatalf("scheduler fallback: pc=%d left=%d regs=%v", pc, left, r)
	}
	sites[1].Scalar = BindWord(func(int, int) int { panic("stop") })
	r[0], r[1], left, fault = IntWord(3), FloatWord(8), 5, 0
	defer func() {
		if recover() != "stop" || fault != 3 || left != 2 {
			t.Fatalf("fault=%d left=%d", fault, left)
		}
	}()
	RunWords(code, r, 0, &left, &fault, nil, sites, nil)
}
