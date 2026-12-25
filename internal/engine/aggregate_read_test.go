package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestAggregateReadBudget(t *testing.T) {
	eq := &EqualPlan{Kind: ArrayOf(Structure, 1), Fields: []KeyField{{Kind: Integer}}, Left: 2, Right: 3, Dst: 4, Equal: true}
	var fn Function
	fn.Size = 8
	fn.Operations = []operation{MakeOperation(eq)}
	fn.Code = []Instruction{
		{Op: OpReadCell, D: 2, A: 0},
		{Op: OpReadCell, D: 3, A: 1},
		{Op: OpBuiltin, D: 4},
		{Op: seqBaseRecordSlice + seqGet, D: 6, A: 5, B: 7},
		{Op: OpGetField, D: 7, A: 6},
		{Op: OpReturn, D: 7},
	}
	fn.Results = []Kind{Integer}
	fn.planAggregateReads()
	if code := fn.ExecutionCode(); code[0].Op != opCompareCells || code[3].Op != opReadElementField {
		t.Fatal("missing aggregate plan", code)
	}
	for _, observe := range []bool{true, false} {
		for split := 1; split <= 5; split++ {
			x, y := storageFields(1), storageFields(1)
			a, b := storage.Records{{X: x}}, storage.Records{{X: y}}
			var f Func
			f.state.Instance = &Instance{elideReady: !observe}
			r := []Slot{{X: storage.NewView(a)}, {X: storage.NewView(b)}, {}, {}, {}, {X: []Slot(a)}, {}, {}}
			f.state.Regs = r
			f.state.Push(&fn, 0, 0)
			step := func(n, pc int) {
				t.Helper()
				if err := ExecuteBatch(&f, &n, nil, nil); err != ErrBudget || n != 0 || f.state.Frames[0].PC != pc {
					t.Fatalf("split %d observe %v: %v, left %d, PC %d", split, observe, err, n, f.state.Frames[0].PC)
				}
			}
			step(split, split)
			x[0].I = 2
			if split < 5 {
				step(5-split, 5)
			}
			want := 1
			if split < 4 {
				want = 2
			}
			if !r[4].B || r[7].I != want {
				t.Fatalf("split %d observe %v: equal %v, field %d want %d", split, observe, r[4].B, r[7].I, want)
			}
		}
	}
	// A second use beyond a jump still needs the original snapshots.
	fn.Exec = nil
	fn.Code[5] = Instruction{Op: vm.Jump, D: 6}
	fn.Code = append(fn.Code, Instruction{Op: vm.Move, D: 7, A: 2}, Instruction{Op: OpReturn, D: 6})
	fn.planAggregateReads()
	if fn.Exec != nil {
		t.Fatal("borrowed a live temporary")
	}
}

func TestElementFieldAliases(t *testing.T) {
	for _, tc := range []struct{ tmp, dst Reg }{{0, 2}, {1, 2}, {2, 2}} {
		var fn Function
		fn.Size = 3
		fn.Code = []Instruction{
			{Op: seqBaseRecordSlice + seqGet, D: tc.tmp, A: 0, B: 1},
			{Op: OpGetField, D: tc.dst, A: tc.tmp},
			{Op: OpReturn},
		}
		fn.planAggregateReads()
		if fn.ExecutionCode()[0].Op != opReadElementField {
			t.Fatal("missing field projection")
		}
		var f Func
		f.state.Instance = &Instance{elideReady: true}
		rows := []Slot{{X: storageFields(1)}, {X: storageFields(2)}}
		r := []Slot{{X: rows}, {I: 1}, {X: rows}}
		f.state.Regs = r
		f.state.Push(&fn, 0, 0)
		n := 2
		if err := ExecuteBatch(&f, &n, nil, nil); err != ErrBudget || r[tc.dst].I != 2 {
			t.Fatalf("tmp=%d dst=%d: %v %v", tc.tmp, tc.dst, r[tc.dst], err)
		}
		if tc.tmp != tc.dst && r[tc.tmp] != (Slot{}) {
			t.Errorf("tmp=%d retained %v", tc.tmp, r[tc.tmp])
		}
	}
}
