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
	// Let the snapshot register overlap the slice, index or field result.
	rows := []Slot{{X: storageFields(1)}, {X: storageFields(2)}}
	for tmp := range Reg(3) {
		var fn Function
		fn.Size = 3
		fn.Code = []Instruction{
			{Op: seqBaseRecordSlice + seqGet, D: tmp, A: 0, B: 1},
			{Op: OpGetField, D: 2, A: tmp},
			{Op: OpReturn},
		}
		fn.planAggregateReads()
		if fn.ExecutionCode()[0].Op != opReadElementField {
			t.Fatal("missing field projection")
		}
		var f Func
		f.state.Instance = &Instance{elideReady: true}
		r := []Slot{{X: rows}, {I: 1}, {}}
		f.state.Regs = r
		f.state.Push(&fn, 0, 0)
		n := 2
		if err := ExecuteBatch(&f, &n, nil, nil); err != ErrBudget || n != 0 {
			t.Fatalf("tmp=r%d: %v, left %d", tmp, err, n)
		}
		if r[2] != vm.Integer(2) || tmp != 2 && r[tmp] != (Slot{}) {
			t.Fatalf("tmp=r%d: %v", tmp, r)
		}
	}
}

func TestArrayViewCellAndOwner(t *testing.T) {
	for _, heap := range []bool{false, true} {
		data := []int{1, 2}
		row := Fields{{X: data}}
		obj := heapObject{cell: Slot{X: row}}
		var addr any = &obj.cell
		if heap {
			addr = &obj
		}
		var fn Function
		fn.Size = 2
		fn.Code = []Instruction{
			{Op: OpArrayView, D: 1, A: 0, B: 1},
			{Op: OpArrayView, D: 0, A: 0, B: 1},
			{Op: OpReturn},
		}
		var f Func
		f.state.Instance = &Instance{finalizers: newFinalizerQueue()}
		r := []Slot{{X: addr}, {Kind: vm.IntKind, I: 3, F: 4, B: true, Text: "stale"}}
		f.state.Regs = r
		f.state.Push(&fn, 0, 0)
		n := 2
		if err := ExecuteBatch(&f, &n, nil, nil); err != ErrBudget || n != 0 {
			t.Fatal(err, n)
		}
		if obj.exposed != heap {
			t.Fatalf("heap %v exposed %v", heap, obj.exposed)
		}
		r[0].X.([]int)[0]++
		if data[0] != 1 || r[1].X.([]int)[0] != 2 {
			t.Fatal("lost copy-on-write or aliased destination")
		}
		for _, v := range r {
			v.X = nil
			if v != (Slot{}) {
				t.Fatal("incomplete array view write", v)
			}
		}
	}
}

func TestAggregateLiveness(t *testing.T) {
	var fn Function
	fn.Size = 5
	fn.Results = []Kind{Integer}
	fn.Code = []Instruction{
		{Op: OpGetField, D: 2, A: 1},
		{Op: vm.Move, D: 2, A: 2},
		{Op: vm.IAdd, D: 3, A: 1, B: 0},
		{Op: OpReadCell, D: 4, A: 2},
		{Op: vm.True, D: 7, A: 3},
		{Op: vm.Move, D: 0, A: 2},
		{Op: vm.Jump, D: 2},
		{Op: OpArrayRead, D: 0, A: 3},
		{Op: OpReturn, D: 0},
		{Op: OpMapNext},
		{Op: vm.CopyInt, D: 0, A: 4, B: 2},
		{Op: vm.Move, D: 1, A: 4},
		{Op: OpReturn, D: 1},
	}
	dead := fn.backwardLiveness()
	for pc := len(fn.Code); pc >= 0; pc-- {
		for r := range Reg(fn.Size) {
			got, want := dead(r, pc), fn.DeadAfter(r, pc)
			if got != want {
				t.Fatalf("pc %d r%d: dead=%v, want %v", pc, r, got, want)
			}
		}
	}
}

func BenchmarkAggregateReads(b *testing.B) { benchmarkElementFields(b, 1026, 1024) }

// Generated wrappers can have far more parameter slots than projections.
func BenchmarkSparseElementFields(b *testing.B) { benchmarkElementFields(b, 4096, 2) }

func benchmarkElementFields(b *testing.B, size, count int) {
	var fn Function
	fn.Size = size
	for i := range count {
		r := Reg(size - count + i)
		fn.Code = append(fn.Code,
			Instruction{Op: seqBaseRecordSlice + seqGet, D: r, B: 1},
			Instruction{Op: OpGetField, D: r, A: r},
		)
	}
	fn.Code = append(fn.Code, Instruction{Op: OpReturn})
	b.ReportAllocs()
	for b.Loop() {
		fn.Exec = nil
		fn.planAggregateReads()
	}
	for i := range count {
		if fn.ExecutionCode()[2*i].Op != opReadElementField {
			b.Fatalf("missing field projection %d", i)
		}
	}
}
