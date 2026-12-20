package memo

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestRecordTransform(t *testing.T) {
	code := []vm.Instruction{{Op: vm.IAdd, B: 1}, {Op: vm.Narrow}, {Op: vm.WriteRef}}
	args := []vm.Value{{}, vm.Integer(3)}
	u := &Update{Mode: Affine}
	u.Fields[0].Effect.Width = 1
	var s Session
	s.Begin(u)
	s.Record(u, code, 2, args)
	s.Begin(u)
	code[0] = vm.Instruction{Op: vm.IAddImm, B: 7}
	s.Record(u, code, 2, args)
	if _, ok := s.Finish(u, false); ok || s.Depth() != 1 {
		t.Fatal("observed call did not unwind")
	}
	if result, ok := s.Finish(u, true); !ok || result != (Transform{1, 10}) {
		t.Fatal(result, ok)
	}
}

func TestSnapshotLimit(t *testing.T) {
	s := Session{State: new(Journal)}
	u := &Update{Mode: Snapshot}
	s.BeginState(u, 0)
	for i := range Limit {
		s.Save(&Key{Function: uint64(i)}, Entry{})
	}
	s.BeginState(u, 0)
	if s.State.Depth() != 1 {
		t.Fatal("started a new log after reaching the cache limit")
	}
	if _, ok := s.Finish(u, true); ok || s.Pending() || s.Len() != Limit {
		t.Fatal("failed to drop outstanding logs while retaining cached children")
	}
}
