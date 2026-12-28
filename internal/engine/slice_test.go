package engine

import "testing"

func TestUnchangedSliceHeaders(t *testing.T) {
	tail := []Reg{1}
	shape := &RecordShape{Zero: Fields{{}}, Slots: 1}
	for _, c := range []SequenceCall{
		{Kind: Integers, Op: "slice", Lo: 1, Hi: 2, Full: true, Limit: 3},
		{Kind: Integers, Op: "append"},
		{Kind: Integers, Op: "append", Spread: true, Args: tail},
		{Kind: ByteSlice, Op: "appendString", Args: tail},
		{Kind: recordSlice, Op: "append", Shape: shape},
		{Kind: recordSlice, Op: "append", Shape: shape, Spread: true, Args: tail},
	} {
		// Overwrite the source register, including unrelated slot metadata.
		r := []Slot{{X: c.Kind.Sequence().array.zero(2), I: 7}, {}, {I: 2}, {I: 2}}
		fn := c.bind()
		if n := testing.AllocsPerRun(100, func() { fn(r) }); n != 0 || r[0].I != 0 || r[0].X == nil {
			t.Errorf("%s %s: %g allocations, result %+v", c.Kind, c.Op, n, r[0])
		}
	}
}

// Under -race, a growing append must not copy the hidden tail. A writer
// may still own that part of the old backing array.
func TestAppendReadsOnlyLength(t *testing.T) {
	a := []int{1, 2}
	r := []Slot{{X: a[:1]}, {I: 3}, {I: 4}}
	c := SequenceCall{Kind: Integers, Op: "append", Args: []Reg{1, 2}}
	done := make(chan struct{})
	go func() {
		a[1] = 5
		close(done)
	}()
	c.bind()(r)
	<-done
	if got := r[0].X.([]int); a[1] != 5 || len(got) != 3 || got[0] != 1 || got[1] != 3 || got[2] != 4 {
		t.Fatalf("append %v, original %v", got, a)
	}
}
