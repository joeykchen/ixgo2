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
		end := Run(code, []Word{3, 2, 0}, pc, &left, &pc, make([]Value, 3), calls, nil)
		if left != 0 || end == 0 {
			t.Fatalf("opcode %d skipped at pc=%d budget=%d", op, end, left)
		}
	}
}
