//go:build !ixgo2_nomemo

package engine

import (
	"math"
	"reflect"

	"github.com/goplus/ixgo2/internal/engine/plan"
	"github.com/goplus/ixgo2/internal/engine/storage"
	"github.com/goplus/ixgo2/internal/memo"
	"github.com/goplus/ixgo2/internal/vm"
)

const MemoEnabled = true

type memoSession = memo.Session
type memoPlan struct{ Update *memo.Update }

func planMemo(p *Program, requested func(Reg) bool) {
	hasGraph := selectMemo(p.code.Funcs, requested, func(id Reg, plan memoPlan) {
		p.code.Funcs[id].Memo, p.code.Funcs[id].memoPlan = true, plan
	})
	if !hasGraph {
		p.code.MemoFields = nil
	}
}

// Only source compilation decides whether the expected reuse is worthwhile.
// Loading or trimming an image rechecks the safety of its requested plans,
// including linear methods selected by earlier compilers.
func selectMemo(funcs []*Function, requested func(Reg) bool, enable func(Reg, memoPlan)) bool {
	graph := make(memo.Graph)
	for _, fn := range funcs {
		if requested != nil && !requested(fn.ID) {
			continue
		}
		if len(fn.Captures) != 0 || len(fn.Results) > len(memo.Entry{}.Values) {
			continue
		}
		if u, edges := fn.updateCandidate(); u != nil {
			graph[fn.ID] = &memo.Node{Calls: edges, Update: u}
			continue
		}
		if len(fn.Results) == 0 {
			continue
		}
		fields := fn.Module.code.MemoFields[fn.ID]
		calls, safe := fn.memoCandidate(fields)
		if !safe {
			continue
		}
		if fields == nil {
			enable(fn.ID, memoPlan{})
		} else {
			graph[fn.ID] = &memo.Node{Calls: calls}
		}
	}
	graph.Finalize(requested != nil)
	for id, m := range graph {
		enable(id, memoPlan{Update: m.Update})
	}
	return len(graph) != 0
}

// A forwarded function parameter cannot be inspected or called by
// this subset. Only value methods may call other pure methods.
func (fn *Function) memoCandidate(fields []Kind) (calls []memo.Call, safe bool) {
	params := fn.Params
	if fields != nil {
		params = params[1:]
	}
	if len(params)+len(fields) > memo.MaxArgs {
		return nil, false
	}
	for _, k := range params {
		if k != Callable && k.StorageKind() > Boolean {
			return nil, false
		}
	}
	for _, k := range fn.Results {
		if k.StorageKind() > Boolean {
			return nil, false
		}
	}
	if fields == nil {
		return nil, fn.SelfCalls(false) >= 2
	}
	safe = plan.ReadOnly(fn.Code[:fn.BodyEnd], true, func(id Reg) bool {
		calls = append(calls, memo.Call{Target: id})
		return true
	})
	return calls, safe
}

func (fn *Function) memoArguments() memo.Arguments {
	a := memo.Arguments{Count: len(fn.Params)}
	for i, k := range fn.Params {
		if k == PointerKind {
			a.Pointers |= 1 << i
		}
	}
	return a
}

func (fn *Function) updateCandidate() (*memo.Update, []memo.Call) {
	if len(fn.Params) > memo.MaxArgs {
		return nil, nil
	}
	args := fn.memoArguments()
	if args.Pointers == 0 {
		return nil, nil
	}
	for _, k := range fn.Params {
		if k != PointerKind && !k.StorageKind().wordKind() {
			return nil, nil
		}
	}
	for _, k := range fn.Results {
		if !k.StorageKind().wordKind() {
			return nil, nil
		}
	}
	return memo.Analyze(fn.Code[:fn.BodyEnd], args, len(fn.Results) != 0,
		func(id Reg) memo.Arguments { return fn.Module.code.Funcs[id].memoArguments() },
		fn.resetKind, func(in Instruction) bool {
			if in.Op == OpFloat32 {
				return Kind(in.B) == Floating
			}
			return in.Op == OpNarrow && Kind(in.B).Narrow()
		})
}

// Only a direct assignment from a numeric parameter or literal proves the
// storage class of a receiver field after bytecode loading.
func (fn *Function) resetKind(src Reg) vm.Kind {
	if int(src) < len(fn.Params) {
		switch fn.Params[src].StorageKind() {
		case Integer:
			return vm.IntKind
		case Floating:
			return vm.FloatKind
		case Boolean:
			return vm.BoolKind
		}
		return 0
	}
	for _, l := range fn.Literals {
		if l.Index == src {
			switch l.Val.Kind {
			case vm.IntKind, vm.FloatKind, vm.BoolKind:
				return l.Val.Kind
			}
		}
	}
	return 0
}

func (fn *Function) installMemoOps() {
	code := fn.ensureExec()
	for pc := range code {
		op := &code[pc].Op
		switch *op {
		case OpCall:
			*op = OpMemoCall
		case OpReturn:
			*op = OpMemoReturn
		case OpWriteRef:
			if fn.Update.Records() {
				*op = OpMemoWriteRef
			}
		}
	}
}

func (fn *Function) MemoKey(args []Slot) (key memo.Key) {
	key.Function = uint64(fn.ID)
	dst := key.Args[:]
	params := fn.Params
	if len(params) > 0 && params[0] == Structure {
		fields := fn.Module.code.MemoFields[fn.ID]
		memoWords(dst, fields, args[0].X.(Fields))
		dst, args, params = dst[len(fields):], args[1:], params[1:]
	}
	memoWords(dst, params, args)
	return key
}

// Read the statically selected field, not the dynamic tag of a register.
// FloatWord compares representations, keeping -0 distinct from +0.
func memoWords(dst []vm.Word, kinds []Kind, src []Slot) {
	for j, k := range kinds {
		switch k.StorageKind() {
		case Integer:
			dst[j] = vm.IntWord(src[j].I)
		case Floating:
			dst[j] = vm.FloatWord(src[j].F)
		case Boolean:
			dst[j] = vm.BoolWord(src[j].B)
		}
	}
}

// A block bounds one frame and its share of the register limit. Charge
// wider frames additional blocks, rounding up. Even a mixed call chain
// costs at most maxCallFrames + maxSlots/memoBlock, which fits uint16.
const MemoBlock = MaxSlots / MaxCallFrames

func (fr *Frame) MemoCost() uint16 {
	return fr.MemoPeak + uint16(1+(fr.Fn.Size-1)/MemoBlock)
}

func MemoCall(f *Func, fn *Function, args, results []Slot) bool {
	if f.state.Cache.SumMisses >= memo.SumMissLimit {
		return false
	}
	canReuse := f.canElideCalls()
	if canReuse && fn.Update.Exact() {
		return f.stateCall(fn, args, results)
	}
	if canReuse && f.state.Cache.Len() != 0 {
		key := fn.MemoKey(args)
		if v, ok := f.lookupMemo(&key); ok {
			if fn.Update == nil {
				fn.publishMemo(v, results)
				return true
			}
			if f.replayUpdate(fn.Update, args, v.Values) {
				return true
			}
		}
	}
	if fn.Update.Transforms() {
		f.state.Cache.Begin(fn.Update.Mode)
	}
	return false
}

func (f *Func) lookupMemo(key *memo.Key) (memo.Entry, bool) {
	v, ok := f.state.Cache.Lookup(key)
	if !ok {
		return memo.Entry{}, false
	}
	// A cached subtree may also fit under a deeper caller. If either
	// limit is in doubt, execute it normally to preserve stack faults.
	parent := &f.state.Frames[len(f.state.Frames)-1]
	base := parent.childBase()
	if len(f.state.Frames)+int(v.Cost) > MaxCallFrames || base+int(v.Cost)*MemoBlock > MaxSlots {
		return memo.Entry{}, false
	}
	parent.MemoPeak = max(parent.MemoPeak, v.Cost)
	return v, true
}

func (fn *Function) publishMemo(v memo.Entry, results []Slot) {
	for j, k := range fn.Results {
		results[j] = unpackWord(v.Values[j], k.StorageKind()).slot
	}
}

func (f *Func) memoReturn(fn *Function, results []Slot) {
	top := len(f.state.Frames) - 1
	if top == 0 || !f.state.Frames[top-1].Fn.Memo {
		f.state.Cache.Reset()
		return
	}
	if f.state.Cache.SumMisses >= memo.SumMissLimit {
		return
	}
	parent := &f.state.Frames[top-1]
	cost := f.state.Frames[top].MemoCost()
	parent.MemoPeak = max(parent.MemoPeak, cost)
	result := memo.Entry{Cost: cost}
	if fn.Update.Transforms() && f.state.Cache.Depth() != 0 {
		result.Values = f.state.Cache.Finish(fn.Update.Mode)
	}
	if !f.canElideCalls() {
		f.state.Cache.Clear()
		return
	}
	if f.state.Cache.Len() >= memo.Limit {
		// No more insertions. Cached children may still be reused.
		if f.state.Cache.State != nil {
			f.state.Cache.State.Discard()
		}
		return
	}
	call := parent.Fn.Code[parent.PC-1]
	// The suspended caller still owns its argument block. Read it before
	// copying results into possibly overlapping destination registers.
	args := f.state.Regs[parent.Base+int(call.B):]
	key := fn.MemoKey(args)
	if u := fn.Update; u.Exact() {
		if !PendingState(f) {
			return
		}
		f.keyInputs(u, args, &key, f.state.Cache.State.Pop())
		after, ok := f.stateID(u, args)
		if !ok {
			return
		}
		result.Output = f.state.Cache.Complete(u, key, after)
	}
	memoWords(result.Values[:], fn.Results, results)
	f.state.Cache.Save(&key, result)
}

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

func (f *Func) restoreFields(u *memo.Update, addr *Slot, before, after vm.Word) {
	if before == after {
		return
	}
	if u.Keys == 1 {
		f.writeField(u.Fields[0], addr, after)
		return
	}
	state := f.state.Cache.State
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
		v = fieldSlot(v, int(field))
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
		if g, ok := p.X.(*globalView); ok && g.k == Float32Kind {
			return g.v.Addr().Interface().(*float32)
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
		return vm.FloatWord(v.F)
	case vm.BoolKind:
		return vm.BoolWord(v.B)
	default:
		return vm.IntWord(v.I)
	}
}

func PendingState(f *Func) bool {
	return f.state.Cache.State != nil && f.state.Cache.State.Depth() != 0
}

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
	p := reflect.ValueOf(addr.X)
	return p.Kind() == reflect.Pointer && !p.IsNil()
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
	if f.state.Cache.Len() != 0 {
		key := fn.MemoKey(args)
		f.keyInputs(u, args, &key, before)
		if v, hit := f.lookupMemo(&key); hit {
			after, effects := f.state.Cache.State.Replay(u, v.Output)
			for j, c := range u.Effects() {
				mode := c.Effect.Mode
				if effects[j] == mode.Identity() {
					continue
				}
				x := mode.Apply(effects[j], f.readField(c, addr))
				if width := c.Effect.Width; width != 0 {
					x = vm.IntWord(narrowInteger(x.Int(), Kind(width)))
				}
				f.writeField(c, addr, x)
			}
			f.restoreFields(u, addr, before, after)
			fn.publishMemo(v, results)
			return true
		}
	}
	if f.state.Cache.Len() < memo.Limit {
		f.state.Cache.State.Begin(u, before)
	}
	return false
}

// Record the operand before the store. A host may edit the destination
// between two Resume calls, independently of the cached subtree.
func (f *Func) recordUpdate(fn *Function, pc int, r []Slot) {
	if f.state.Cache.SumMisses >= memo.SumMissLimit {
		return
	}
	u := fn.Update
	if u.Exact() {
		if PendingState(f) {
			f.state.Cache.State.Record(u, pc-1, r)
		}
		return
	}
	if u.Fields[0].Effect.Width != 0 {
		pc--
	}
	op := fn.Code[pc-2]
	t, _ := memo.TransformFor(op.Op, &r[op.B])
	f.state.Cache.Compose(u.Mode, t)
}

func (f *Func) replayUpdate(u *memo.Update, args []Slot, t memo.Transform) bool {
	if t == u.Mode.Identity() {
		return true
	}
	addr := args[u.Param]
	cell := u.Fields[0]
	field, width := cell.Path[0], cell.Effect.Width
	v := f.readRef(addr, field)
	if u.Mode == memo.FloatSum {
		precision := uint(53)
		if width != 0 {
			precision = 24
		}
		sum, ok := f.state.Cache.Sum(t, v.F, precision)
		if !ok {
			return false
		}
		v.F = sum
	} else {
		v.I = u.Mode.Apply(t, vm.IntWord(v.I)).Int()
		if width != 0 {
			v.I = narrowInteger(v.I, Kind(width))
		}
	}
	f.writeRef(addr, field, v)
	f.state.Cache.Compose(u.Mode, t)
	return true
}
