package vm

import "testing"

func TestArithmeticFaultPosition(t *testing.T) {
	for op, operand := range map[ExecOpcode]int{IDiv: 0, IRem: 0, Shl: -1, Shr: -1} {
		code := []Instruction{{Op: Zero, D: 2}, {Op: op, B: 1}, {Op: Zero}}
		if op.LocalValue() || op.LeafOperand() != 0 || !op.ScalarRegisters() {
			t.Fatalf("opcode %d needs a fault position", op)
		}
		for _, scalar := range []bool{true, false} {
			func() {
				pc, budget := 0, 5
				defer func() {
					if recover() == nil || pc != 2 || budget != 3 {
						t.Fatalf("op %v scalar %t: expected fault at pc 2 with 3 remaining, got %d and %d", op, scalar, pc, budget)
					}
				}()
				if scalar {
					RunWordFrame(code, []Word{7, IntWord(operand), 0}, 0, &budget, &pc, nil, nil, nil, nil)
				} else {
					RunValueFrame(code, []Value{Integer(7), Integer(operand), {}}, 0, &budget, &pc, nil, nil, nil, nil)
				}
			}()
		}
	}
}

// A bound body must read the live window, including updates made by its
// first instruction. The reference VM also checks stale slot tags and cost.
func TestValueLoop(t *testing.T) {
	ops := []ExecOpcode{IAdd, ISub, IMul, Xor, FAdd, FSub, FMul, FDiv}
	for _, first := range ops {
		for _, second := range ops {
			code := []Instruction{
				{Op: Zero},
				{Op: first, D: 2, A: 0, B: 1},
				{Op: second, D: 2, A: 2, B: 1},
			}
			var got, want [3]Value
			loop := BindValues(code, got[:], 1)
			if bound := loop.IntOps(); (len(bound) == 2) != (first < FAdd && second < FAdd) {
				t.Fatalf("integer binding for %v", code)
			}
			for j := 1; j <= 4; j++ {
				got = [3]Value{Integer(j), Integer(3), Str("stale")}
				if first >= FAdd {
					got[0], got[1] = Number(-float64(j)), Number(1.5)
				}
				want = got
				budget, reference := 5, 5
				loop.Run(&budget)
				RunValues(code, want[:], 1, &reference)
				if got != want || budget != reference {
					t.Fatalf("%v got %v, %d left, want %v, %d left", code, got, budget, want, reference)
				}
			}
		}
	}
}

func TestValueLoopFallback(t *testing.T) {
	add := Instruction{Op: IAdd, D: 1, A: 0, B: 1}
	for _, code := range [][]Instruction{
		nil, {add, add, add}, {add, {Op: Zero}}, {{Op: Jump, D: 2}, add},
	} {
		got := [2]Value{Integer(1), Integer(2)}
		want := got
		loop := BindValues(code, got[:], 0)
		if len(loop.IntOps()) != 0 {
			t.Fatal("unexpected fast path", code)
		}
		left, reference := 10, 10
		loop.Run(&left)
		RunValues(code, want[:], 0, &reference)
		if got != want || left != reference {
			t.Fatalf("%v got %v, %d left, want %v, %d left", code, got, left, want, reference)
		}
	}
}
