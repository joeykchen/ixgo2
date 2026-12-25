package engine

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// A snapshot keeps private link state while the image writer discovers functions.
type snapshot struct {
	ProgramImage
	program *Program
	bound   map[*DynamicType]bool
	debug   []any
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
	if img.program.code.EncodeDebug != nil {
		img.debug = slices.Grow(img.debug, refs)
	} else {
		img.DebugTypes.Roots = slices.Grow(img.DebugTypes.Roots, refs)
	}
	cells := make([][2]Reg, captures)
	start := len(img.Functions)
	img.Functions = append(img.Functions, make([]FunctionImage, len(batch))...)
	for j, f := range batch {
		out := &img.Functions[start+j]
		out.Code = takeWindow(&code, len(f.Code))
		if f.CallPlans != nil {
			out.Calls = takeWindow(&calls, len(f.CallPlans))
		}
		if len(f.Literals) > 0 {
			out.Literals = takeWindow(&literals, len(f.Literals))
		}
		if len(f.Captures) > 0 {
			out.Captures = takeWindow(&cells, len(f.Captures))
		}
		if err := out.save(f, img.bound); err != nil {
			return err
		}
		if len(f.Refs) == 0 {
			continue
		}
		out.Refs = takeWindow(&debug, len(f.Refs))
		for i := range f.Refs {
			out.Refs[i] = f.Refs[i].DebugRef
		}
		// Loaded images keep their type table. Copy only the roots in
		// publication order, without materializing any compiler objects.
		if src := f.Refs[0].source; src != nil {
			img.DebugTypes.Nodes = src.table.Nodes
			roots := src.table.Roots[f.debugStart : f.debugStart+len(f.Refs)]
			img.DebugTypes.Roots = append(img.DebugTypes.Roots, roots...)
		} else {
			for i := range f.Refs {
				img.debug = append(img.debug, f.Refs[i].Object)
			}
		}
	}
	return nil
}

// Finish checks memo eligibility on the retained subgraph and emits debug
// roots in the same order as the saved functions.
func (img *snapshot) Finish(order []*Function, ids map[Reg]Reg) error {
	p := img.program
	if ids != nil && len(order) < len(p.code.Funcs) && slices.ContainsFunc(order, func(fn *Function) bool { return fn.Memo }) {
		for i := range img.Functions {
			img.Functions[i].Memo = false
		}
		selectMemo(order, func(id Reg) bool { return p.code.Funcs[id].Memo }, func(id Reg, _ memoPlan) {
			img.Functions[ids[id]].Memo = true
		})
	}
	if len(img.debug) > 0 {
		table, err := p.code.EncodeDebug(img.debug)
		if err != nil {
			return err
		}
		img.DebugTypes = table
	}
	return nil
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
	for j, v := range f.Literals {
		x := v.Val
		if o, ok := f.addresses[v.Index]; ok {
			out.Literals[j] = ImageLiteral{Index: v.Index, Address: &o}
			continue
		}
		if v.Boxed != Void {
			x = scalarSlot(reflect.ValueOf(x.X))
			x.Kind = imageBoxedFlag | vm.Kind(v.Boxed)
		}
		literal := ImageLiteral{Index: v.Index, Kind: x.Kind, Bool: x.B, Int: x.I, Float: math.Float64bits(x.F), Text: x.Text}
		var err error
		switch obj := x.X.(type) {
		case nil:
		case *CallbackHost:
			literal.Reentry, err = obj.saveImage(f.Module)
		case NativeQuery:
			literal.Query, err = QueryName(obj)
		case *Selection:
			literal.Select, err = obj.saveImage()
		case *RecordShape:
			literal.Record, err = obj.SaveImage()
		case *DynamicType:
			if bound[obj] {
				literal.Bound = obj.ID
			} else {
				literal.Dynamic, err = obj.saveImage(f.Module)
			}
		case error:
			literal.Error, err = imageErrorName(obj)
		case *TableFactory:
			literal.Factory = obj.SaveImage()
		case *BoundFunc:
			literal.Direct = &obj.functionLayout
		case *BoundMethod:
			literal.Adapter = &obj.methodLayout
		case MethodSite:
			literal.Method = &imageMethod{ID: obj.Key.ID, Signature: obj.Key.Signature, Direct: obj.Direct}
			literal.Method.Function, err = f.Module.imageTarget(obj.Native)
		case *Closure:
			literal.Closure, err = f.Module.imageTarget(obj)
		default:
			err = fmt.Errorf("cannot save literal %T", obj)
		}
		if err != nil {
			return fmt.Errorf("ixgo2: %s: %w", f.Name, err)
		}
		out.Literals[j] = literal
	}
	if fields, ok := f.Module.code.MemoFields[f.ID]; ok {
		out.MemoReceiver = &imageMemoReceiver{Fields: fields}
	}
	for j, c := range f.Captures {
		out.Captures[j] = [2]Reg{c.Src, c.Dst}
	}

	return out.SaveInputs(f)
}

func (s *Selection) saveImage() (*bytecode.Select, error) {
	out := &bytecode.Select{Fallback: s.Fallback, Arms: make([]bytecode.SelectArm, len(s.Arms))}
	for j, arm := range s.Arms {
		in, err := saveInstruction(arm.Instruction)
		if err != nil {
			return nil, err
		}
		out.Arms[j] = bytecode.SelectArm{Code: in, Target: arm.PC}
	}
	return out, nil
}
