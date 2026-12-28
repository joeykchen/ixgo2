package libcall

import (
	"context"
	"time"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// No script frames, closures, or user values are reachable from the
// native deadline timer. CancelFunc releases the timer immediately.
type contextState struct {
	context.Context
	cancel context.CancelFunc
}

func contextSlot(ctx context.Context, cancel context.CancelFunc) Slot {
	return Slot{X: &contextState{ctx, cancel}}
}

func slotContext(s Slot) *contextState { return s.X.(*contextState) }

var Context = map[string]Adapter{
	"root": Func[func(bool) any](func(r []Slot, d, x, _ uint16) {
		base := context.Background()
		if r[x].Bool() {
			base = context.TODO()
		}
		r[d] = contextSlot(base, nil)
	}),
	"derive": Func[func(any) any](func(r []Slot, d, x, _ uint16) {
		r[d] = contextSlot(context.WithCancel(slotContext(r[x]).Context))
	}),
	"until": Func[func(any, time.Time) any](func(r []Slot, d, x, y uint16) {
		r[d] = contextSlot(context.WithDeadline(slotContext(r[x]).Context, slotTime(r[y])))
	}),
	"done": Func[func(any) <-chan struct{}](func(r []Slot, d, x, _ uint16) {
		ch := slotContext(r[x]).Done()
		r[d] = Slot{}
		if ch != nil {
			r[d] = Slot{X: ch}
		}
	}),
	"reason": Func[func(any) error](func(r []Slot, d, x, _ uint16) { r[d] = Slot{X: slotContext(r[x]).Err()} }),
	"deadline": Func[func(any) (time.Time, bool)](func(r []Slot, d, x, _ uint16) {
		t, ok := slotContext(r[x]).Deadline()
		r[d], r[d+1] = TimeSlot(t), vm.Boolean(ok)
	}),
	"cancel": Func[func(any)](func(r []Slot, _, x, _ uint16) { slotContext(r[x]).cancel() }),
}
