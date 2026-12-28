package engine

import (
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/joeykchen/ixgo2/internal/engine/libcall"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// ErrWouldBlock suspends a call before an unavailable channel operation.
// Another call on this instance can complete the transfer. Resume continues
// after it or retries with the original operands. Cancel discards the call.
var ErrWouldBlock = errors.New("ixgo2: channel operation would block")

// Keep three consecutive directions for each representation. The Go type
// checker and interface descriptors retain the exact element type.
const channelBase Kind = 64

// Keep the original wire order even though reflect numbers the two
// directional channels in the opposite order.
var ChannelDirs = [...]reflect.ChanDir{reflect.BothDir, reflect.SendDir, reflect.RecvDir}

var channelElements = [...]Kind{Integer, Floating, Boolean, Text, ReferenceKind, AnyKind}

// Chan shares a native channel with the script. Like a bidirectional
// script channel it can also be passed to send-only and receive-only parameters.
func Chan[C chan int | chan float64 | chan bool | chan string | chan any](ch C) Value {
	v := Value{k: ChannelType(nativeChannelKind(ch), reflect.BothDir)}
	if ch != nil {
		v.slot.X = ch
	}
	return v
}

func nativeChannelKind(ch any) Kind {
	switch ch.(type) {
	case chan int:
		return Integer
	case chan float64:
		return Floating
	case chan bool:
		return Boolean
	case chan string:
		return Text
	case chan any:
		return AnyKind
	default:
		return Void
	}
}

func ChannelType(elem Kind, dir reflect.ChanDir) Kind {
	for i, k := range channelElements {
		if k == elem {
			return channelBase + Kind(i)*3 + Kind(slices.Index(ChannelDirs[:], dir))
		}
	}
	return Void
}

func (k Kind) channelOffset() Kind { return k - channelBase }

func (k Kind) IsChannel() bool {
	return k.channelOffset() < 3*Kind(len(channelElements))
}

func (k Kind) ChannelElem() Kind { return channelElements[k.channelOffset()/3] }

func (k Kind) channelDir() reflect.ChanDir {
	return ChannelDirs[k.channelOffset()%3]
}

func (k Kind) ScriptChannel() bool { return k.IsChannel() && k.ChannelElem() == ReferenceKind }

func (k Kind) accepts(src Kind) bool {
	return k == src || k.IsChannel() && src == k-k.channelOffset()%3
}

func (v Value) channelValue() any {
	switch v.k.ChannelElem() {
	case Integer:
		return channelHandle[int](v)
	case Floating:
		return channelHandle[float64](v)
	case Boolean:
		return channelHandle[bool](v)
	case Text:
		return channelHandle[string](v)
	case AnyKind:
		return channelHandle[any](v)
	}
	panic("script-only channel")
}

// Values obtained from an interface assertion can be directional already.
func channelSides[T any](x any) (chan<- T, <-chan T) {
	switch ch := x.(type) {
	case chan T:
		return ch, ch
	case chan<- T:
		return ch, nil
	case <-chan T:
		return nil, ch
	}
	return nil, nil
}

// Interface equality also compares dynamic direction. Channel equality
// compares just the underlying channel, even when the directions differ.
func sameChannel(a, b any) bool {
	return a == b || a != nil && b != nil && reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

// All channel directions and payloads share these queries.
// A nil script channel may have no Go value.
func channelSize(x any, op Opcode) int {
	if x == nil {
		return 0
	}
	ch := reflect.ValueOf(x)
	if op == OpChanCap {
		return ch.Cap()
	}
	return ch.Len()
}

func channelHandle[T any](v Value) any {
	send, recv := channelSides[T](v.slot.X)
	switch v.k.channelDir() {
	case reflect.SendDir:
		return send
	case reflect.RecvDir:
		return recv
	}
	ch, _ := v.slot.X.(chan T)
	return ch
}

// D names the payload, A the channel (capacity for make), B the element
// kind. A failed send or receive leaves all registers unchanged.
func channelStep(r []Slot, in Instruction) bool {
	switch Kind(in.B) {
	case Integer:
		return channelOp(r, in, &r[in.D].I)
	case Floating:
		return scalarChannel(r, in, r[in.D].Float(), vm.Number)
	case Boolean:
		return scalarChannel(r, in, r[in.D].Bool(), vm.Boolean)
	case Text:
		return scalarChannel(r, in, r[in.D].Text(), vm.Str)
	case AnyKind:
		return channelOp(r, in, &r[in.D].X)
	case ReferenceKind:
		if in.Op == OpChanRecv || in.Op == OpChanRecvOK {
			switch ch := r[in.A].X.(type) {
			case <-chan time.Time:
				return receiveSignal(r, in, ch, libcall.TimeSlot)
			case <-chan struct{}:
				return receiveSignal(r, in, ch, func(struct{}) Slot { return Slot{X: Fields{}} })
			}
		}
		// Preserve the full slot for script-only values.
		return channelOp(r, in, &r[in.D])
	}
	panic("invalid channel element")
}

// A blocked receive must not publish an ok flag. Call only after
// committing the payload, including for a closed channel.
func setReceiveOK(r []Slot, in Instruction, ok bool) {
	if in.Op == OpChanRecvOK {
		r[in.D+1].PutBool(ok)
	}
}

// Ready signal channels have only two supported element types. Keep their
// non-blocking receive on the typed channel path instead of reflect.TryRecv,
// which allocates a reflect.Value on every resumed operation.
func receiveSignal[T any](r []Slot, in Instruction, ch <-chan T, assign func(T) Slot) bool {
	value, ok, ready := tryReceive(ch)
	if !ready {
		return false
	}
	r[in.D] = assign(value)
	setReceiveOK(r, in, ok)
	return true
}

// Distinguish closed channels (ready with !ok) from unavailable ones.
func tryReceive[T any](ch <-chan T) (value T, ok, ready bool) {
	select {
	case value, ok = <-ch:
		return value, ok, true
	default:
		return value, false, false
	}
}

// A timer carries a native time.Time until a receive commits. Ordinary
// script-only channels carry private slots and require no conversion.
func assignReceive(r []Slot, in Instruction, value reflect.Value, ok bool) {
	x := value.Interface()
	if Kind(in.B) == ReferenceKind {
		switch v := x.(type) {
		case struct{}:
			r[in.D] = Slot{X: Fields{}}
		case time.Time:
			r[in.D] = libcall.TimeSlot(v)
		case Slot:
			r[in.D] = v
		default:
			panic("unsupported native signal channel")
		}
	} else {
		r[in.D], _ = assertValue(x, Kind(in.B))
	}
	setReceiveOK(r, in, ok)
}

type channelSizeError struct{}

func (channelSizeError) Error() string { return "makechan: size out of range" }
func (channelSizeError) RuntimeError() {}

// Commit converted values only after a successful receive.
func scalarChannel[T any](r []Slot, in Instruction, v T, slot func(T) Slot) bool {
	if !channelOp(r, in, &v) {
		return false
	}
	if in.Op == OpChanRecv || in.Op == OpChanRecvOK {
		r[in.D] = slot(v)
	}
	return true
}

func channelOp[T any](r []Slot, in Instruction, payload *T) bool {
	if in.Op == OpChanMake {
		n := r[in.A].I
		if n > MaxElements {
			// A private slot may represent a zero-size script element.
			if Kind(in.B) != ReferenceKind && uint64(n) > storage.MaxMakeLen[T]() {
				panic(channelSizeError{})
			}
			panic("channel capacity exceeds limit")
		}
		r[in.D] = Slot{X: make(chan T, n)}
		return true
	}
	send, recv := channelSides[T](r[in.A].X)
	switch in.Op {
	case OpChanSend:
		select {
		case send <- *payload:
		default:
			return false
		}
	case OpChanRecv, OpChanRecvOK:
		v, ok, ready := tryReceive(recv)
		if !ready {
			return false
		}
		*payload = v
		setReceiveOK(r, in, ok)
	case OpChanClose:
		close(send)
	}
	return true
}
