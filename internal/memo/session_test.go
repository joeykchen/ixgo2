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

func TestSessionCollisions(t *testing.T) {
	var s Session
	// The two keys with the same first word differ only in the last
	// argument. The third changes the function and the fourth the high bits.
	keys := []Key{
		{Function: 1, Args: [MaxArgs]vm.Word{4}},
		{Function: 1, Args: [MaxArgs]vm.Word{4, MaxArgs - 1: 1}},
		{Function: 33, Args: [MaxArgs]vm.Word{4}},
		{Function: 1, Args: [MaxArgs]vm.Word{4 | 1<<63}},
	}
	for pass := range 2 {
		for j := range keys {
			if _, ok := s.Lookup(&keys[j]); ok {
				t.Fatal("stale or colliding key", pass, j)
			}
			s.Save(&keys[j], Entry{})
			s.Save(&keys[j], Entry{Cost: uint16(j + 1), Output: uint16(10 + j)})
		}
		if s.Len() != len(keys) {
			t.Fatal("unexpected distinct keys", s.Len())
		}
		for j := range keys {
			if e, ok := s.Lookup(&keys[j]); !ok || e.Cost != uint16(j+1) || e.Output != uint16(10+j) {
				t.Fatal("lost entry", pass, j, e)
			}
		}
		s.Reset()
		if !s.Empty() || s.Len() != 0 {
			t.Fatal("nonempty after reset")
		}
	}
}
