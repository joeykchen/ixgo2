//go:build !ixgo2_nomemo

package engine

import (
	"math"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/memo"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Only the VM knows how to read an address from a register or a borrowed
// host cell. No such address is retained by the cache.
func (f *Func) keyInputs(u *memo.Update, args []Slot, key *memo.Key, state vm.Word) {
	key.Args[u.Param] = state
	if u.Input != 0 {
		key.Args[u.Input-1] = f.inputWord(u, args)
	}
}

func (f *Func) inputWord(u *memo.Update, args []Slot) vm.Word {
	return f.readField(memo.Field{Kind: vm.IntKind}, &args[u.Input-1])
}

func (f *Func) snapshotFields(u *memo.Update, args []Slot, dst []vm.Word) {
	for i, field := range u.Fields[:len(dst)] {
		dst[i] = f.readField(field, &args[u.Param])
	}
}

func (f *Func) stateID(u *memo.Update, args []Slot) (vm.Word, bool) {
	switch u.Keys {
	case 0:
		return 0, true
	case 1:
		return f.readField(u.Fields[0], &args[u.Param]), true
	}
	var key memo.Tuple
	f.snapshotFields(u, args, key[:u.Keys])
	return f.state.Cache.State.Intern(key)
}

// A narrow integer field wraps after its transform, whether it is the
// only destination or one column of a mixed receiver snapshot.
func applyInteger(effect memo.Effect, t memo.Transform, input vm.Word) vm.Word {
	v := effect.Mode.Apply(t, input)
	if effect.Width != 0 {
		v = vm.IntWord(narrowInteger(v.Int(), Kind(effect.Width)))
	}
	return v
}

func (f *Func) replayState(u *memo.Update, addr *Slot, before vm.Word, output uint16) {
	state := f.state.Cache.State
	after, effects := state.Replay(u, output)
	for j, field := range u.Effects() {
		if effects[j] != field.Effect.Mode.Identity() {
			v := applyInteger(field.Effect, effects[j], f.readField(field, addr))
			f.writeField(field, addr, v)
		}
	}
	if before == after {
		return
	}
	if u.Keys == 1 {
		f.writeField(u.Fields[0], addr, after)
		return
	}
	a, b := state.Tuple(before), state.Tuple(after)
	for j, field := range u.Fields[:u.Keys] {
		if a[j] != b[j] {
			f.writeField(field, addr, b[j])
		}
	}
}

// An ancestor can be replaced between resumes. Resolve the entire path
// against the current receiver, without retaining addresses into a record.
func (f *Func) nestedField(p memo.Path, addr *Slot) *Slot {
	v := f.location(*addr, p[0])
	for _, field := range p[1:] {
		if field == 0 {
			break
		}
		v = storage.FieldCell(v, int(field))
	}
	return v
}

func (f *Func) writeField(u memo.Field, addr *Slot, after vm.Word) {
	if p := borrowedFloat32(addr); p != nil {
		*p = math.Float32frombits(uint32(after))
		return
	}
	var value Slot
	switch u.Kind {
	case vm.FloatKind:
		value = vm.Number(after.Float())
	case vm.BoolKind:
		value = vm.Boolean(after.Bool())
	default:
		value = vm.Integer(after.Int())
	}
	if u.Path[1] != 0 {
		storage.Store(f.nestedField(u.Path, addr), value)
	} else {
		f.writeRef(*addr, u.Path[0], value)
	}
}

// A global may acquire its native cell at any suspension. Preserve
// raw float32 payloads for both kinds of borrowed storage.
func borrowedFloat32(addr *Slot) *float32 {
	switch p := addr.X.(type) {
	case *float32:
		return p
	case *Slot:
		if g, ok := p.X.(*float32Cell); ok {
			return (*float32)(g)
		}
	}
	return nil
}

func (f *Func) readField(u memo.Field, addr *Slot) vm.Word {
	// Common native words and plain script cells need no slot conversion.
	switch p := addr.X.(type) {
	case *float64:
		return vm.FloatWord(*p)
	case *int:
		return vm.IntWord(*p)
	case *int64:
		return vm.IntWord(int(*p))
	}
	// Loading a signaling NaN through the VM's float64 slot can quiet
	// it. A borrowed float32 cell exposes all of its original bits.
	if p := borrowedFloat32(addr); p != nil {
		// Separate native zero from script zero. The tag cannot
		// occur in the float64 representation of a float32.
		return 1<<32 | vm.Word(math.Float32bits(*p))
	}
	var v *Slot
	if u.Path[1] != 0 {
		value := storage.Read(*f.nestedField(u.Path, addr))
		v = &value
	} else if v = storage.PlainCell(addr, u.Path[0]); v == nil {
		value := f.readRef(*addr, u.Path[0])
		v = &value
	}
	switch u.Kind {
	case vm.FloatKind:
		return vm.FloatWord(v.Float())
	case vm.BoolKind:
		return vm.BoolWord(v.Bool())
	default:
		return vm.IntWord(v.I)
	}
}

func PendingState(f *Func) bool { return f.state.Cache.Pending() }

func (f *Func) currentState() (snapshot memo.Checkpoint) {
	// The oldest pending frame holds every input on which the subtree
	// depends, even while a descendant consumes only a copied value.
	owner := &f.state.Frames[len(f.state.Frames)-f.state.Cache.State.Depth()]
	u := owner.Fn.Update
	args := f.state.Regs[owner.Base:]
	f.snapshotFields(u, args, snapshot.Fields[:u.Count])
	if u.Input != 0 {
		snapshot.Input = f.inputWord(u, args)
	}
	return
}

func (f *Func) suspendState() { f.state.Cache.State.Suspended = f.currentState() }

// The caller can modify borrowed storage between Resume calls. Completed
// entries remain valid, but every open ancestor has observed an external
// effect and must not publish that run as a result of its original input.
func (f *Func) resumeState() {
	if !f.canElideCalls() || f.currentState() != f.state.Cache.State.Suspended {
		f.state.Cache.State.Discard()
	}
}

func memoAddress(addr *Slot) bool {
	if addr.I < 0 {
		return true
	}
	switch p := addr.X.(type) {
	case *Slot:
		return p != nil
	case *heapObject:
		return p != nil
	case *nativeRecord:
		return p != nil
	}
	k, zero := scalarPointer(addr.X)
	return k != Void && !zero
}

func (f *Func) stateCall(fn *Function, args, results []Slot) bool {
	u := fn.Update
	addr := &args[u.Param]
	// Do not introduce a dereference for a skipped nil or projected pointer.
	if !PendingState(f) {
		if !memoAddress(addr) {
			return false
		}
		// A field address may name the receiver's own destination.
		if u.Input != 0 {
			input := &args[u.Input-1]
			if input.I > 0 || !memoAddress(input) {
				return false
			}
		}
	}
	if f.state.Cache.State == nil {
		f.state.Cache.State = new(memo.Journal)
	}
	before, ok := f.stateID(u, args)
	if !ok {
		return false
	}
	if !f.state.Cache.Empty() {
		key := fn.MemoKey(args)
		f.keyInputs(u, args, &key, before)
		if v, hit := f.lookupMemo(&key); hit {
			f.replayState(u, addr, before, v.Output)
			fn.publishMemo(v, results)
			return true
		}
	}
	f.state.Cache.BeginState(u, before)
	return false
}

func (f *Func) recordUpdate(fn *Function, pc int, r []Slot) {
	f.state.Cache.Record(fn.Update, fn.Code, pc-1, r)
}

func (f *Func) replayUpdate(u *memo.Update, args []Slot, t memo.Transform) bool {
	if t == u.Mode.Identity() {
		return true
	}
	addr := args[u.Param]
	cell := u.Fields[0]
	field := cell.Path[0]
	v := f.readRef(addr, field)
	if u.Mode == memo.FloatSum {
		sum, ok := f.state.Cache.ReplaySum(t, v.Float(), cell.Effect.Width)
		if !ok {
			return false
		}
		v.PutFloat(sum)
	} else {
		v.I = applyInteger(cell.Effect, t, vm.IntWord(v.I)).Int()
	}
	f.writeRef(addr, field, v)
	f.state.Cache.Compose(u.Mode, t)
	return true
}
