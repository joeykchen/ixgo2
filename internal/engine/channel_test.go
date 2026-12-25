package engine

import (
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestSignalReceiveTypedChannels(t *testing.T) {
	closed := make(chan struct{})
	close(closed)
	for _, op := range []vm.Opcode{OpChanRecv, OpChanRecvOK} {
		r := []Slot{{X: (<-chan struct{})(closed)}, {}, {}}
		if !channelStep(r, Instruction{Op: op, D: 1, A: 0, B: Reg(ReferenceKind)}) {
			t.Fatal("closed signal did not receive")
		}
		if op == OpChanRecvOK && !r[2].B {
			t.Fatal("closed signal reported ok")
		}
	}
	ready := make(chan struct{}, 1)
	r := []Slot{{X: (<-chan struct{})(ready)}, {}, {}}
	if channelStep(r, Instruction{Op: OpChanRecv, D: 1, A: 0, B: Reg(ReferenceKind)}) {
		t.Fatal("empty signal received")
	}
	ready <- struct{}{}
	if !channelStep(r, Instruction{Op: OpChanRecv, D: 1, A: 0, B: Reg(ReferenceKind)}) {
		t.Fatal("ready signal did not receive")
	}

	timer := make(chan time.Time, 1)
	timer <- time.Unix(123, 456)
	r = []Slot{{X: (<-chan time.Time)(timer)}, {}, {}}
	if !channelStep(r, Instruction{Op: OpChanRecv, D: 1, A: 0, B: Reg(ReferenceKind)}) || r[1].X == nil {
		t.Fatal("timer signal was not converted")
	}
}
