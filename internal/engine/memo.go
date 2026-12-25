//go:build !ixgo2_nomemo

package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/memo"
	"github.com/joeykchen/ixgo2/internal/vm"
)

const MemoEnabled = true

type memoSession = memo.Session
type memoPlan struct{ Update *memo.Update }

func planMemo(p *Program, requested func(Reg) bool) {
	selectMemo(p.code.Funcs, requested, func(id Reg, plan memoPlan) {
		p.code.Funcs[id].Memo, p.code.Funcs[id].memoPlan = true, plan
	})
	// Discard receiver keys of methods that did not pass the analysis.
	for id := range p.code.MemoFields {
		if !p.code.Funcs[id].Memo {
			delete(p.code.MemoFields, id)
		}
	}
	if len(p.code.MemoFields) == 0 {
		p.code.MemoFields = nil
	}
}

// Only source compilation decides whether the expected reuse is worthwhile.
// Loading or trimming an image rechecks the safety of its requested plans,
// including linear methods selected by earlier compilers.
func selectMemo(funcs []*Function, requested func(Reg) bool, enable func(Reg, memoPlan)) {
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
	if f.state.Cache.Disabled() {
		return false
	}
	canReuse := f.canElideCalls()
	if canReuse && fn.Update.Exact() {
		return f.stateCall(fn, args, results)
	}
	if canReuse && !f.state.Cache.Empty() {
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
	f.state.Cache.Begin(fn.Update)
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
		results[j] = unpackWord(v.Values[j], k.StorageKind())
	}
}

func (f *Func) memoReturn(fn *Function, results []Slot) {
	top := len(f.state.Frames) - 1
	if top == 0 || !f.state.Frames[top-1].Fn.Memo {
		f.state.Cache.Reset()
		return
	}
	if f.state.Cache.Disabled() {
		return
	}
	parent := &f.state.Frames[top-1]
	cost := f.state.Frames[top].MemoCost()
	parent.MemoPeak = max(parent.MemoPeak, cost)
	values, ok := f.state.Cache.Finish(fn.Update, f.canElideCalls())
	if !ok {
		return
	}
	result := memo.Entry{Cost: cost, Values: values}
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
