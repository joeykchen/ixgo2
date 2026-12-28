package engine

import (
	"reflect"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestSignalReceiveTypedChannels(t *testing.T) {
	for _, op := range []Opcode{OpChanRecv, OpChanRecvOK} {
		ch := make(chan struct{}, 1)
		r := []Slot{{X: (<-chan struct{})(ch)}, {I: 42}, vm.Boolean(true)}
		in := Instruction{Op: op, D: 1, B: Reg(ReferenceKind)}
		if channelStep(r, in) || r[1].I != 42 || !r[2].Bool() {
			t.Fatalf("%v: blocked receive changed the results", op)
		}
		ch <- struct{}{}
		if !channelStep(r, in) || r[1].X == nil {
			t.Fatalf("%v: ready signal was not converted", op)
		}
		close(ch)
		if !channelStep(r, in) || op == OpChanRecvOK && r[2].Bool() {
			t.Fatalf("%v: closed signal did not report closure", op)
		}
	}

	timer := make(chan time.Time, 1)
	timer <- time.Unix(123, 456)
	r := []Slot{{X: (<-chan time.Time)(timer)}, {}, {}}
	if !channelStep(r, Instruction{Op: OpChanRecv, D: 1, A: 0, B: Reg(ReferenceKind)}) || r[1].X == nil {
		t.Fatal("timer signal was not converted")
	}
	timer <- time.Unix(789, 123)
	r = []Slot{{X: (<-chan time.Time)(timer)}, {}, {}}
	if !channelStep(r, Instruction{Op: OpChanRecvOK, D: 1, A: 0, B: Reg(ReferenceKind)}) || !r[2].Bool() {
		t.Fatal("timer signal did not report a successful receive")
	}
}

func TestTryReceiveDistinguishesEmptyAndClosed(t *testing.T) {
	open := make(chan int, 1)
	if _, ok, ready := tryReceive(open); ok || ready {
		t.Fatalf("empty receive = ok %v, ready %v", ok, ready)
	}
	open <- 9
	if value, ok, ready := tryReceive(open); value != 9 || !ok || !ready {
		t.Fatalf("ready receive = (%d, %v, %v)", value, ok, ready)
	}
	close(open)
	if value, ok, ready := tryReceive(open); value != 0 || ok || !ready {
		t.Fatalf("closed receive = (%d, %v, %v)", value, ok, ready)
	}
}

func TestChannelMetadataAcrossDirections(t *testing.T) {
	for _, elem := range channelElements {
		for _, dir := range ChannelDirs {
			kind := ChannelType(elem, dir)
			if !kind.IsChannel() || kind.ChannelElem() != elem || kind.channelDir() != dir {
				t.Fatalf("channel metadata mismatch for %v/%v: %v", elem, dir, kind)
			}
		}
	}
	if ChannelType(Void, reflect.BothDir) != Void {
		t.Fatal("unsupported channel element produced a channel kind")
	}
}
