package engine

import (
	"cmp"
	"context"
	"math/bits"
	"sync/atomic"
	"time"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func State(f *Func) *funcState { return &f.state }

const (
	initialFrameCapacity = 4
	smallStackSlots      = 32 // keep small register windows warm across calls
	inlineWordCapacity   = 3  // fits the same allocation class as Func on 64-bit Go
)

// Only pointer-free words share the handle allocation. Frames and
// tagged registers can be reclaimed on growth or Release.
func allocFunc(entry *Function) *Func {
	if !entry.Scalar || entry.Size < 1 || entry.Size > inlineWordCapacity {
		return new(Func)
	}
	x := new(struct {
		Func
		words [inlineWordCapacity]vm.Word
	})
	x.state.Words = x.words[:0:entry.Size]
	return &x.Func
}

func NewFunc(i *Instance, f *Function) *Func {
	fn := allocFunc(f)
	fn.Budget = i.config.Budget
	fn.state.bind(i, f)
	// On 64-bit Go adjacent 112-byte frames can share a hot cache line.
	if bits.UintSize == 64 && f.entryFrames == 1 {
		block := new(struct {
			frame [1]Frame
			_     [16]byte
		})
		fn.state.Frames = block.frame[:0]
	} else {
		fn.state.Frames = make([]Frame, 0, cmp.Or(f.entryFrames, initialFrameCapacity))
	}
	if f.Scalar {
		fn.initWords(f, 0)
	} else {
		// With a single frame, eight-slot windows no longer alternate
		// with four-frame stacks in the same 448-byte allocation class.
		n := f.Size
		if bits.UintSize == 64 && f.entryFrames == 1 && n == 8 {
			n++
		}
		fn.state.Regs = make([]Slot, n)[:f.Size:f.Size]
	}
	return fn
}

type Func struct {
	Budget int
	// KeepWorkers preserves unfinished script goroutines after a normal
	// return. Call or Resume delivers the root result first. While
	// WorkersPending reports true, use Resume to run them or Cancel to
	// discard them. No script goroutine runs in the background.
	KeepWorkers bool
	// PropagateHostPanics allows host schedulers to unwind a script on cancellation.
	PropagateHostPanics bool
	running             atomic.Bool
	state               funcState
}

// Release can drop every reference while keeping the handle's guard intact.
type funcState struct {
	observing *debugValue
	activity  *trace.Activity
	Entry     *Function
	env       *Closure
	Instance  *Instance
	callStack
	owners        map[*heapObject]struct{}
	Cache         memoSession
	Words         []vm.Word
	epoch         uint64 // instance generation at Call, valid through suspension
	taskID        uint64 // zero-based within one task group, root is always 0
	mapIterHint   uint8
	parked        bool // also covers buffered and nil channels with no wait node
	exitMode      exitMode
	deferCacheLen uint8 // retained defer slots
	group         *taskGroup
	waiting       *channelWait
	outerHost     *callbackSession
	callbacks     int // synchronous hosts parked across all active stacks of the root call
	hostScratch   *hostScratch
	floatBoxCache *boxCache
	intBoxCache   *boxCache
	locals        []Slot
	freeDefers    *deferred
	freePanic     *scriptPanic
}

// New handles and recycled callback stacks use the same frame limit.
func (s *funcState) bind(i *Instance, entry *Function) {
	s.Instance, s.Entry = i, entry
	s.frameLimit = int32(i.config.MaxCallFrames)
}

func (f *Func) suspended() bool { return len(f.state.Frames) != 0 || f.state.group != nil }

// Claim the handle before reading its stack or any field cleared by Release.
// Different handles can reenter through the host, including iter.Pull. The
// caller still serializes access to the instance and its shared globals.
func (f *Func) begin() error {
	if f == nil {
		return ErrReleased
	}
	if !f.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	if f.state.Entry == nil {
		f.running.Store(false)
		return ErrReleased
	}
	active := &f.state.Instance.active
	if n := active.Load(); n < 0 || !active.CompareAndSwap(n, n+1) {
		f.running.Store(false)
		return ErrBusy
	}
	// A reentrant handle owns its own suspension. Only a host that runs
	// on this handle may yield back to it.
	if i := f.state.Instance; i.hostSession != nil {
		f.state.outerHost, i.hostSession = i.hostSession, nil
	}
	return nil
}

func (f *Func) end() {
	if s := &f.state; len(s.locals) != 0 && !f.suspended() {
		tail := s.locals[s.Entry.localCount:]
		for i := range tail {
			// Only private, typed backing cells survive a completed call.
			// Never retain their previous string or any script references.
			switch cell := tail[i].X.(type) {
			case *boolCell, *floatCell, *stringCell:
				cell.(storage.Cell).StoreSlot(Slot{})
			default:
				tail[i] = Slot{}
			}
		}
	}
	if host := f.state.outerHost; host != nil {
		f.state.Instance.hostSession, f.state.outerHost = host, nil
	}
	f.state.Instance.active.Add(-1)
	f.running.Store(false)
}

// Release detaches a bound function from its instance and any captured
// variables. Other handles remain valid. Cancel a suspended call first.
// Release is idempotent. Copies of the same handle return ErrReleased
// from Call and Resume. Serialize access with other uses of this instance.
func (f *Func) Release() error {
	if f == nil {
		return nil
	}
	if !f.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer f.running.Store(false)
	if f.suspended() {
		return ErrBusy
	}
	f.state = funcState{}
	f.Budget, f.KeepWorkers, f.PropagateHostPanics = 0, false, false
	return nil
}

// Call starts a fresh invocation. On ErrYield, ErrBudget or ErrWouldBlock,
// use Resume or Cancel.
// For a variadic parameter, pass individual values or a final slice of the
// declared type. The latter shares its backing array, as in a Go spread call.
// Use Pointer for *T parameters where T is a built-in scalar.
// Function arguments must be non-nil values from this instance with matching
// signatures. The callee shares captured cells but uses its own call stack.
func (f *Func) Call(args ...Value) (Value, error) {
	return f.call(nil, nil, args)
}

// CallContext waits for blocked channel operations until ctx is canceled.
// Cancellation discards this call's tasks at the next instruction slice,
// host return or suspension and returns ctx.Err(). It cannot interrupt a
// running host function. A nil ctx keeps Call's nonblocking behavior.
// The instruction budget still applies, including across blocked operations.
func (f *Func) CallContext(ctx context.Context, args ...Value) (Value, error) {
	return f.call(ctx, nil, args)
}

// CallUntil is a nonblocking Call with an additional deadline. Before each
// scheduler slice, an expired deadline suspends the call with ErrBudget.
// A slice may run past the deadline, including any synchronous host work.
// The deadline is not retained across suspensions.
func (f *Func) CallUntil(deadline time.Time, args ...Value) (Value, error) {
	return f.call(nil, &deadline, args)
}

func (f *Func) call(ctx context.Context, deadline *time.Time, args []Value) (result Value, err error) {
	if err := f.begin(); err != nil {
		return Value{}, err
	}
	defer f.end()
	if f.suspended() {
		return Value{}, ErrBusy
	}
	entry := f.state.Entry
	// Word layouts admit only fixed scalar parameters. Keep normal
	// arity errors and validate every argument before changing registers.
	if f.state.Words != nil && len(args) == len(entry.Params) {
		for j, k := range entry.Params {
			if args[j].k != k {
				return Value{}, f.argumentError(j, k, args[j])
			}
		}
		for j := range args {
			f.state.Words[j] = packWord(&args[j].slot)
		}
	} else {
		args, err := f.prepareArgs(args)
		if err != nil {
			return Value{}, err
		}
		for j, v := range args {
			if entry.Params[j] == InterfaceKind {
				// An explicitly bound stream remains a host value, even if
				// its concrete scalar type also has a script binding.
				f.state.Regs[j] = v.slot
			} else {
				f.state.Regs[j] = f.state.Instance.inputSlot(v)
			}
		}
	}
	f.pushEntry()
	err = f.run(ctx, deadline, &result)
	return result, err
}

// Arguments are already in the entry registers or packed word window.
func (f *Func) pushEntry() {
	f.state.epoch = f.state.Instance.epoch
	if f.state.Words != nil {
		// NewFunc reserves the root frame and initializes its literals.
		f.state.Frames = f.state.Frames[:1]
		f.state.Frames[0] = Frame{Fn: f.state.Entry}
		return
	}
	f.state.Push(f.state.Entry, 0, 0)
	if f.state.env != nil {
		f.state.env.install(f.state.Regs, false)
	}
}

func (f *Func) Resume() (Value, error) {
	return f.resume(nil, nil)
}

// ResumeContext supplies a context for this resume only. No previous
// context is retained across a budget suspension or explicit yield.
func (f *Func) ResumeContext(ctx context.Context) (Value, error) {
	return f.resume(ctx, nil)
}

// ResumeUntil applies CallUntil's deadline rule to one resume.
func (f *Func) ResumeUntil(deadline time.Time) (Value, error) {
	return f.resume(nil, &deadline)
}

func (f *Func) resume(ctx context.Context, deadline *time.Time) (result Value, err error) {
	if err := f.begin(); err != nil {
		return Value{}, err
	}
	defer f.end()
	if !f.suspended() {
		return Value{}, ErrIdle
	}
	// A restart must not continue a frame suspended before Abort.
	if f.state.epoch != f.state.Instance.epoch {
		f.discard()
		return f.abortedResult(), nil
	}
	err = f.run(ctx, deadline, &result)
	return result, err
}

// Cancel discards suspended frames. Global writes and host effects are preserved.
// All tasks detach before frame hooks, tracker notifications and parked host
// defers run. A panic in any of them still allows the remaining cleanup to run.
func (f *Func) Cancel() error {
	if err := f.begin(); err != nil {
		if err == ErrReleased {
			return nil
		}
		return err
	}
	defer f.end()
	f.discard()
	return nil
}
