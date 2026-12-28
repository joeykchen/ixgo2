package vm

import "testing"

// Verify the compiler's explicit whitelist against the actual dispatcher.
// A newly admitted opcode must consume a step and cannot read tagged slots.
func TestScalarOpcodes(t *testing.T) {
	calls := []NativeCall{{Scalar: BindWord(func(r []Word, d, x, y uint16) { r[d] = 1 })}}
	for op := ExecOpcode(0); op < Extension; op++ {
		if !op.Scalar() {
			continue
		}
		code := []Instruction{{Op: op, D: 2, A: 0, B: 1}}
		pc, left := 0, 1
		end := RunWordFrame(code, []Word{3, 2, 0}, pc, &left, &pc, make([]Value, 3), calls, nil, nil)
		if left != 0 || end == 0 {
			t.Fatalf("opcode %d skipped at pc=%d budget=%d", op, end, left)
		}
	}
}

func TestWordLeafBudget(t *testing.T) {
	code := []Instruction{{Op: Call, D: 2, B: 1}, {Op: Return, D: 2}}
	for _, tc := range []struct {
		leaf WordLeaf
		want int
	}{
		{WordLeaf{Op: ISub, A: 1, Cost: 3}, 7},
		{WordLeaf{Op: IAddImm, A: 1, B: 65531, Cost: 3}, 5},
	} {
		for budget := 1; budget <= 6; budget++ {
			r := []Word{0, IntWord(3), IntWord(10)}
			left := budget
			pc := RunWordFrame(code, r, 0, &left, nil, nil, nil, nil, []WordLeaf{tc.leaf})
			if budget < 4 {
				if pc != 0 || left != budget || r[2].Int() != 10 {
					t.Fatalf("partial leaf: pc=%d left=%d regs=%v", pc, left, r)
				}
			} else if pc != 1 || left != budget-4 || r[2].Int() != tc.want {
				t.Fatalf("completed leaf: pc=%d left=%d regs=%v", pc, left, r)
			}
		}
	}
}

func TestWordLeafTargets(t *testing.T) {
	code := []Instruction{
		{Op: Call, D: 1, A: 1},
		{Op: Call, D: 2, A: 2, B: 1},
		{Op: Call, A: 0},
	}
	leaves := []WordLeaf{
		{},
		{Op: IAddImm, B: 4, Cost: 2},
		{Op: IMul, Cost: 3},
	}
	for _, tc := range []struct{ budget, pc, left, x, y int }{
		{2, 0, 2, 0, 0},
		{6, 1, 3, 7, 0},
		{7, 2, 0, 7, 49},
		{12, 2, 5, 7, 49},
	} {
		r := []Word{IntWord(3), 0, 0}
		left := tc.budget
		pc := RunWordFrame(code, r, 0, &left, nil, nil, nil, nil, leaves)
		if pc != tc.pc || left != tc.left || r[1].Int() != tc.x || r[2].Int() != tc.y {
			t.Fatalf("budget=%d: pc=%d left=%d regs=%v", tc.budget, pc, left, r)
		}
	}
}

func TestWordExpressionAliasedResult(t *testing.T) {
	code := []Instruction{{Op: Call, D: 1, B: 1}}
	leaves := []WordLeaf{{Cost: 5, Body: &WordExpression{
		Params: 2, Result: 3,
		Literals: []WordLiteral{{Index: 2, Value: FloatWord(2.5)}},
		Ops: []Instruction{
			{Op: FAdd, D: 3, A: 0, B: 1},
			{Op: FMul, D: 4, A: 3, B: 2},
			{Op: FSub, D: 3, A: 4, B: 0},
		},
	}}}
	for budget := 1; budget <= 7; budget++ {
		r := []Word{1, FloatWord(2), FloatWord(3)}
		left := budget
		pc := RunWordFrame(code, r, 0, &left, nil, nil, nil, nil, leaves)
		wantPC, wantLeft, want := 0, budget, 2.0
		if budget >= 6 {
			wantPC, wantLeft, want = 1, budget-6, 10.5
		}
		if pc != wantPC || left != wantLeft || r[0] != 1 || r[1].Float() != want || r[2].Float() != 3 {
			t.Fatalf("budget=%d: pc=%d left=%d regs=%v", budget, pc, left, r)
		}
	}
}

func TestWordHostContinuation(t *testing.T) {
	for _, next := range []Instruction{{Op: Next, A: 1, B: 4}, {Op: NextImm, A: 1, B: 4}} {
		code := []Instruction{{Op: Host, D: 0}, {Op: IAdd, D: 2, A: 2, B: 0}, next, {Op: Return, D: 2}}
		for _, halt := range []bool{false, true} {
			for budget := 1; budget <= 13; budget++ {
				var stop Interrupt
				calls := 0
				sites := []NativeCall{{X: 1, Y: 3, Scalar: BindWord(func(i, k int) int {
					calls++
					if halt && calls == 2 {
						stop.Stop()
					}
					return i + k
				})}}
				r := []Word{0, 0, 0, 1, 4}
				left, fault := budget, 0
				pc := RunWordFrame(code, r, 0, &left, &fault, nil, sites, &Poll{Abort: &stop}, nil)
				steps := min(12, budget)
				if halt && steps >= 4 {
					steps = 4
				}
				applied := (steps + 1) / 3
				wantPC, wantLeft := steps%3, 0
				if steps == 12 {
					wantPC, wantLeft = 3, budget-12
				}
				if calls != (steps+2)/3 || r[1].Int() != steps/3 || r[2].Int() != applied*(applied+1)/2 ||
					pc != wantPC || fault != 1 || left != wantLeft {
					t.Fatalf("halt=%t budget=%d: calls=%d pc=%d left=%d registers=%v", halt, budget, calls, pc, left, r)
				}
			}
		}
	}
}

func TestWordHostContinuationFault(t *testing.T) {
	code := []Instruction{{Op: Host, D: 0}, {Op: FAdd, D: 2, A: 2, B: 0}, {Op: NextImm, A: 1, B: 4}}
	calls := 0
	sites := []NativeCall{{Scalar: BindWord(func(x, y float64) float64 {
		calls++
		if calls == 3 {
			panic("stop")
		}
		return 1.25
	})}}
	regs := [3]Word{}
	left, pc := 12, 0
	defer func() {
		if recover() != "stop" || pc != 1 || left != 5 || calls != 3 || regs[1].Int() != 2 || regs[2].Float() != 2.5 {
			t.Fatalf("calls=%d pc=%d left=%d registers=%v", calls, pc, left, regs)
		}
	}()
	RunWordFrame(code, regs[:], 0, &left, &pc, nil, sites, nil, nil)
}

// Every operation admitted by the planner must also work in both dispatchers.
// Overwrite an input so a path that reads it after publishing the result fails.
func TestLeafLayouts(t *testing.T) {
	for op := Invalid; op < Extension; op++ {
		var v []Value
		var w []Word
		switch op.LeafOperand() {
		case 0:
			continue
		case IntKind:
			v, w = []Value{Integer(-7), Integer(3)}, []Word{IntWord(-7), IntWord(3)}
		case FloatKind:
			v, w = []Value{Number(-1.25), Number(3.5)}, []Word{FloatWord(-1.25), FloatWord(3.5)}
		case BoolKind:
			v, w = []Value{Boolean(true), Boolean(false)}, []Word{1, 0}
		default:
			t.Fatalf("unexpected operand for opcode %d", op)
		}
		if !op.LocalValue() || !op.ScalarRegisters() {
			t.Fatalf("opcode %d requires a full frame", op)
		}
		code := []Instruction{{Op: op, D: 1, B: 1}}
		leaf := EvalLeaf(code, 1, []Word{w[0], w[1]})
		n, m := 1, 1
		RunValues(code, v, 0, &n)
		runWords(code, w, 0, &m)
		var want Word
		switch v[1].Kind() {
		case IntKind:
			want = IntWord(v[1].I)
		case FloatKind:
			want = FloatWord(v[1].Float())
		case BoolKind:
			want = BoolWord(v[1].Bool())
		default:
			t.Fatalf("opcode %d returned %+v", op, v[1])
		}
		if n != 0 || m != 0 || leaf != want || w[1] != want {
			t.Fatalf("opcode %d: leaf %x, word %x, value %x, budgets %d/%d", op, leaf, w[1], want, n, m)
		}
	}
}
