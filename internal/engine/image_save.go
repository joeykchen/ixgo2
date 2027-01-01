package engine

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

// A snapshot keeps private link state while the image writer discovers functions.
type snapshot struct {
	ProgramImage
	program *Program
	bound   map[*DynamicType]bool
}

// Snapshot captures the program metadata shared by all entry points.
// A full image borrows the class plan. Renumbering methods needs a private copy.
func Snapshot(p *Program, rewriteClasses bool) (*snapshot, error) {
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
	if rewriteClasses {
		img.Classes = p.Classes()
	} else {
		img.Classes = p.code.Classes
	}
	if len(p.code.groupZeros) != 0 {
		methods := groupCopyMethods(img.Classes)
		img.GroupShapes = make([]ImageRecord, len(methods))
		for j, method := range methods {
			if zero := p.code.groupZeros[method]; zero != nil {
				rows, err := saveRecord(Fields{{X: zero}})
				if err != nil {
					return nil, err
				}
				img.GroupShapes[j] = rows
			}
		}
	}
	if err := img.saveAggregates(p); err != nil {
		return nil, err
	}
	// Receiver aliases, literals and native bindings share a type identity.
	reflected := len(p.code.Reflected)
	hasSymbols := p.code.Symbols != nil || reflected != 0
	if p.code.Exports != nil || hasSymbols {
		img.bound = make(map[*DynamicType]bool, reflected)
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
		w := symbolWriter{img.Symbols, p, img.bound, make(map[Type]int, reflected)}
		if err := w.save(); err != nil {
			return nil, err
		}
	}
	if n := len(p.code.Globals); n > 0 {
		img.Variables = make([]bytecode.Variable[Kind], 0, n)
		for name, v := range p.code.Globals {
			img.Variables = append(img.Variables, bytecode.Variable[Kind]{Name: name, Index: v.Index, Kind: v.Kind})
		}
		slices.SortFunc(img.Variables, func(a, b bytecode.Variable[Kind]) int {
			return strings.Compare(a.Name, b.Name)
		})
	}
	for _, v := range p.code.Init {
		img.Init = append(img.Init, v.ID)
	}
	return img, nil
}

// Append saves one batch in discovery order, sharing backing arrays across
// the batch. Never copy live adapters or the optimized instruction stream.
func (img *snapshot) Append(batch []*Function) error {
	var hosts, lits, captures, signatures int
	for _, f := range batch {
		if f.Module != img.program || len(f.Calls) != len(f.CallPlans) || slices.ContainsFunc(f.CallPlans, HostCallPlan.local) {
			return fmt.Errorf("ixgo2: %s requires process-local operations", f.Name)
		}
		hosts += len(f.CallPlans)
		lits += len(f.Literals)
		captures += len(f.Captures)
		signatures += f.signatureSlots()
	}
	calls := make([]HostCall, hosts)
	literals := make([]ImageLiteral, lits)
	cells := make([][2]Reg, captures)
	ids := make([]int, signatures)
	start := len(img.Functions)
	img.Functions = append(img.Functions, make([]FunctionImage, len(batch))...)
	for j, f := range batch {
		out := &img.Functions[start+j]
		if f.CallPlans != nil {
			out.Calls = takeWindow(&calls, len(f.CallPlans))
		}
		out.Literals = optionalWindow(&literals, len(f.Literals))
		out.Captures = optionalWindow(&cells, len(f.Captures))
		out.Signatures = optionalWindow(&ids, f.signatureSlots())
		if err := out.save(f, img.bound); err != nil {
			return err
		}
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
	// Borrow references like locations, keeping empty lists absent on the wire.
	if len(f.Refs) != 0 {
		out.Refs = slices.Clip(f.Refs)
	}
	out.Memo, out.Atomic, out.Variadic = f.Memo, f.Atomic, f.Variadic
	out.MethodWrap, out.HostWrap = f.MethodWrap, f.HostWrap
	for j := range f.CallPlans {
		out.Calls[j] = f.CallPlans[j].HostCall
	}
	if err := checkCode(f.Code, f.Name); err != nil {
		return err
	}
	out.Code = f.Code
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

func (f *Function) signatureSlots() int {
	if f.SignatureID != 0 || slices.ContainsFunc(f.inputs, func(p ParamBinding) bool { return p.Callback != 0 }) {
		return len(f.Params) + 1
	}
	return 0
}

// Image positions are one-based. Signature zero belongs to the function itself.
func (v *FunctionImage) SaveInputs(f *Function) error {
	setSignature := func(index, id int) {
		if v.Signatures == nil {
			v.Signatures = make([]int, len(f.Params)+1)
		}
		v.Signatures[index] = id
	}
	if f.SignatureID != 0 {
		setSignature(0, f.SignatureID)
	}
	for j, param := range f.inputs {
		switch {
		case param.Callback != 0:
			setSignature(j+1, param.Callback)
		case param.Pointer != Void:
			if !param.Pointer.pointerElement() || j >= len(f.Params) || f.Params[j] != PointerKind {
				return fmt.Errorf("ixgo2: invalid pointer argument %d for %s", j+1, f.Name)
			}
			v.Pointers = append(v.Pointers, bytecode.PointerArg[Kind]{Arg: j + 1, Elem: param.Pointer})
		case param.Stream != nil:
			v.Streams = append(v.Streams, bytecode.StreamArg{Arg: j + 1, Method: param.Stream.name})
		}
	}
	return nil
}
