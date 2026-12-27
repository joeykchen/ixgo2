package vm

import "testing"

func TestArithmeticFaultPosition(t *testing.T) {
	for op, operand := range map[ExecOpcode]int{IDiv: 0, IRem: 0, Shl: -1, Shr: -1} {
		code := []Instruction{{Op: Zero, D: 2}, {Op: op, B: 1}, {Op: Zero}}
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
