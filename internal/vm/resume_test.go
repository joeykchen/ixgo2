package vm

import "testing"

func TestResumeBudget(t *testing.T) {
	code := []Instruction{
		{Op: IAdd, D: 0, A: 0, B: 1},
		{Op: Extension},
		{Op: Extension + 1},
	}

	regs := []Value{Integer(5), Integer(3)}
	left := 4
	if pc := RunValues(code, regs, 0, &left, nil, nil, nil, nil); pc != 1 || left != 3 || regs[0] != Integer(8) {
		t.Fatalf("extension at %d, left=%d, registers=%v", pc, left, regs)
	}
	left--
	if pc := RunValues(code, regs, 2, &left, nil, nil, nil, nil); pc != 2 || left != 2 {
		t.Fatalf("second extension at %d, left=%d", pc, left)
	}
}
