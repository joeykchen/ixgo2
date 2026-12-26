package engine

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

// A snapshot keeps private link state while the image writer discovers functions.
type snapshot struct {
	ProgramImage
	program *Program
	bound   map[*DynamicType]bool
}

// Snapshot captures the program metadata shared by all entry points.
func Snapshot(p *Program) (*snapshot, error) {
	if p == nil || p.code.Files == nil {
		return nil, fmt.Errorf("ixgo2: no compiled program")
	}
	if len(p.code.ReplTypes) != 0 {
		return nil, fmt.Errorf("ixgo2: program requires process-local metadata")
	}
	img := &snapshot{program: p}
	img.Target = p.code.Target
	img.Globals, img.Tracing, img.Finalizers = p.code.GlobalCount, p.code.Tracing, p.code.Finalizers
	img.saveEmbedded(p)
	img.ScopeDigests = p.code.scopeDigests
	img.CallbackIDs = bytecode.Entries(p.code.CallbackIDs)
	if err := img.saveAggregates(p); err != nil {
		return nil, err
	}
	// Receiver aliases, literals and native bindings share a type identity.
	hasSymbols := p.code.Symbols != nil || len(p.code.Reflected) != 0
	if p.code.Exports != nil || hasSymbols {
		img.bound = make(map[*DynamicType]bool)
	}
	if p.code.Exports != nil {
		var err error
		img.Exports, err = p.saveExports(img.bound)
		if err != nil {
			return nil, err
		}
	}
	if hasSymbols {
		img.Symbols = &imageSymbols{ReflectionOnly: p.code.Symbols == nil}
		w := symbolWriter{img.Symbols, p, img.bound, map[Type]int{}}
		if err := w.save(); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.code.Globals)) {
		v := p.code.Globals[name]
		img.Variables = append(img.Variables, bytecode.Variable[Kind]{Name: name, Index: v.Index, Kind: v.Kind})
	}
	for _, v := range p.code.Init {
		img.Init = append(img.Init, v.ID)
	}
	return img, nil
}

// Append saves one batch in discovery order, sharing backing arrays across
// the batch. Never copy live adapters or the optimized instruction stream.
func (img *snapshot) Append(batch []*Function) error {
	var n, hosts, lits, refs, captures int
	for _, f := range batch {
		if f.Module != img.program || len(f.Calls) != len(f.CallPlans) || slices.ContainsFunc(f.CallPlans, HostCallPlan.local) {
			return fmt.Errorf("ixgo2: %s requires process-local operations", f.Name)
		}
		n += len(f.Code)
		hosts += len(f.CallPlans)
		lits += len(f.Literals)
		refs += len(f.Refs)
		captures += len(f.Captures)
	}
	code := make([]bytecode.Instruction, n)
	calls := make([]HostCall, hosts)
	literals := make([]ImageLiteral, lits)
	debug := make([]DebugRef, refs)
	cells := make([][2]Reg, captures)
	start := len(img.Functions)
	img.Functions = append(img.Functions, make([]FunctionImage, len(batch))...)
	for j, f := range batch {
		out := &img.Functions[start+j]
		out.Code = takeWindow(&code, len(f.Code))
		if f.CallPlans != nil {
			out.Calls = takeWindow(&calls, len(f.CallPlans))
		}
		out.Literals = optionalWindow(&literals, len(f.Literals))
		out.Captures = optionalWindow(&cells, len(f.Captures))
		if err := out.save(f, img.bound); err != nil {
			return err
		}
		out.Refs = optionalWindow(&debug, len(f.Refs))
		copy(out.Refs, f.Refs)
	}
	return nil
}

// Preserve absent fields in the image mask. Call tables separately
// distinguish absent metadata from a present, empty table.
func optionalWindow[T any](rest *[]T, n int) []T {
	if n == 0 {
		return nil
	}
	return takeWindow(rest, n)
}

// RestrictMemo checks memo eligibility on the retained subgraph.
func (img *snapshot) RestrictMemo(order []*Function, ids map[Reg]Reg) {
	p := img.program
	if len(order) == len(p.code.Funcs) || !slices.ContainsFunc(order, func(fn *Function) bool { return fn.Memo }) {
		return
	}
	for i := range img.Functions {
		img.Functions[i].Memo = false
	}
	selectMemo(order, func(id Reg) bool { return p.code.Funcs[id].Memo }, func(id Reg, _ memoPlan) {
		img.Functions[ids[id]].Memo = true
	})
	if len(p.code.MemoFields) == 0 {
		return
	}
	// A helper may outlive the branching caller that needed its key.
	for i, fn := range order {
		if fn.Memo && !img.Functions[i].Memo {
			img.Functions[i].MemoReceiver = nil
		}
	}
}

func (out *FunctionImage) save(f *Function, bound map[*DynamicType]bool) error {
	out.Name, out.Qualified, out.Entry = f.Name, f.Qualified, f.Entry
	out.Size, out.BodyEnd, out.RangeCell = f.Size, f.BodyEnd, f.RangeCell
	out.Params, out.Results, out.Locations = f.Params, f.Results, f.Locations
	out.Memo, out.Atomic, out.Variadic = f.Memo, f.Atomic, f.Variadic
	out.MethodWrap, out.HostWrap = f.MethodWrap, f.HostWrap
	for j := range f.CallPlans {
		out.Calls[j] = f.CallPlans[j].HostCall
	}
	for pc, in := range f.Code {
		v, err := saveInstruction(in)
		if err != nil {
			return fmt.Errorf("%s at pc %d: %w", f.Name, pc, err)
		}
		out.Code[pc] = v
	}
	for _, op := range f.Operations {
		if op.plan == nil { // Reflection adapters rebuild both conversions from the type signature.
			continue
		}
		plan, err := op.saveImage()
		if err != nil {
			return fmt.Errorf("ixgo2: %s: %w", f.Name, err)
		}
		out.Operations = append(out.Operations, plan)
	}
	for j := range f.Literals {
		if err := out.Literals[j].save(f, &f.Literals[j], bound); err != nil {
			return fmt.Errorf("ixgo2: %s: %w", f.Name, err)
		}
	}
	if fields, ok := f.Module.code.MemoFields[f.ID]; ok {
		out.MemoReceiver = &imageMemoReceiver{Fields: fields}
	}
	for j, c := range f.Captures {
		out.Captures[j] = [2]Reg{c.Src, c.Dst}
	}
	return out.SaveInputs(f)
}

func pointerKindOf(t reflect.Type) (Kind, error) {
	for k := Integer; k <= Complex128Kind; k++ {
		if t != nil && pointerType(k) == t {
			return k, nil
		}
	}
	return Void, fmt.Errorf("ixgo2: unsupported pointer type %v", t)
}

// Image positions are one-based. Signature zero belongs to the function itself.
func (v *FunctionImage) SaveInputs(f *Function) error {
	if f.SignatureID != 0 {
		v.Signatures = make([]int, len(f.Params)+1)
		v.Signatures[0] = f.SignatureID
	}
	for j, param := range f.inputs {
		switch {
		case param.Callback != 0:
			if v.Signatures == nil {
				v.Signatures = make([]int, len(f.Params)+1)
			}
			v.Signatures[j+1] = param.Callback
		case param.Pointer != nil:
			elem, err := pointerKindOf(param.Pointer)
			if err != nil {
				return err
			}
			v.Pointers = append(v.Pointers, bytecode.PointerArg[Kind]{Arg: j + 1, Elem: elem})
		case param.Stream != nil:
			v.Streams = append(v.Streams, bytecode.StreamArg{Arg: j + 1, Method: param.Stream.name})
		}
	}
	return nil
}
