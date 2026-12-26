package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestEntryFrameCapacity(t *testing.T) {
	entry := func(code ...Instruction) *Function {
		return &Function{FunctionCode: FunctionCode{Size: 1, Code: code}}
	}
	funcs := []*Function{
		entry(Instruction{Op: OpCall, A: 2}, Instruction{Op: OpCall, A: 1}),
		entry(Instruction{Op: OpCall, A: 2}, Instruction{Op: OpCall, A: 3}),
		entry(Instruction{Op: OpReturn}),
		entry(Instruction{Op: OpReturn}),
		entry(Instruction{Op: OpCall, A: 4}),
		entry(Instruction{Op: OpIndirect}),
		entry(Instruction{Op: OpDefer}),
	}
	for j, fn := range funcs {
		fn.ID = Reg(j)
	}
	Link(&Code{Funcs: funcs}, nil, false)
	for j, want := range []int{4, 2, 1, 1, 4, 4, 4} {
		f := NewFunc(new(Instance), funcs[j])
		if got := cap(f.state.Frames); got != want {
			t.Fatalf("entry %d reserved %d frames, want %d", j, got, want)
		}
	}
}

func TestBoundWordStorage(t *testing.T) {
	i := new(Instance)
	for _, size := range []int{1, inlineWordCapacity, inlineWordCapacity + 1, 1<<16 - 1} {
		fn := new(Function)
		fn.Size, fn.Scalar = size, true
		fn.Literals = []Literal{{Index: Reg(size - 1), Val: vm.Integer(42)}}
		f := NewFunc(i, fn)
		if len(f.state.Words) != size || f.state.Words[size-1].Int() != 42 || f.state.Regs != nil {
			t.Fatalf("invalid word window for %d registers", size)
		}
		if f.Release() != nil || f.state.Words != nil || f.state.Frames != nil || f.state.Instance != nil {
			t.Fatal("release retained call storage")
		}
	}
}

func TestBoundRegisterWindow(t *testing.T) {
	for _, size := range []int{7, 8, 9} {
		fn := new(Function)
		fn.Size, fn.entryFrames = size, 1
		f := NewFunc(new(Instance), fn)
		if len(f.state.Regs) != size || cap(f.state.Regs) != size || cap(f.state.Frames) != 1 {
			t.Fatalf("unexpected initial window for %d slots", size)
		}
	}
}
