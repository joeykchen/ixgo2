package engine

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/goplus/ixgo2/internal/bytecode"
	"github.com/goplus/ixgo2/internal/vm"
)

// Snapshot collects the persistent state reachable from the selected entries.
// It never copies a live host adapter or the optimized instruction stream.
func Snapshot(p *Program, entries []string) (*ProgramImage, error) {
	if p == nil || p.code.Files == nil {
		return nil, fmt.Errorf("ixgo2: no compiled program")
	}
	if len(p.code.ReplTypes) != 0 {
		return nil, fmt.Errorf("ixgo2: program requires process-local metadata")
	}
	img := ProgramImage{Globals: p.code.GlobalCount, Tracing: p.code.Tracing, Finalizers: p.code.Finalizers}
	img.saveEmbedded(p)
	img.ScopeDigests = p.code.scopeDigests
	img.CallbackIDs = bytecode.Entries(p.code.CallbackIDs)
	if err := img.saveAggregates(p); err != nil {
		return nil, err
	}
	// Receiver aliases, literals and native bindings share a type identity.
	bound := map[*DynamicType]bool{}
	if p.code.Exports != nil {
		var err error
		img.Exports, err = p.saveExports(bound)
		if err != nil {
			return nil, err
		}
	}
	if p.code.Symbols != nil || len(p.code.Reflected) > 0 {
		img.Symbols = &imageSymbols{ReflectionOnly: p.code.Symbols == nil}
		w := symbolWriter{img.Symbols, p, bound, map[Type]int{}}
		if err := w.save(); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.code.Globals)) {
		v := p.code.Globals[name]
		img.Variables = append(img.Variables, bytecode.Variable[Kind]{Name: name, Index: v.Index, Kind: v.Kind})
	}
	img.Names = bytecode.Entries(p.code.Names)
	for _, v := range p.code.Init {
		img.Init = append(img.Init, v.ID)
	}
	x, err := p.functionOrder(&img, entries)
	if err != nil {
		return nil, err
	}
	var debug []any
	var code []bytecode.Instruction
	var calls []HostCall
	var literals []ImageLiteral
	img.Functions = make([]FunctionImage, 0, len(x.order))
	// In an entry-point image, each saved body can enqueue more functions.
	for j := 0; j < len(x.order); j++ {
		f := x.order[j]
		if f.Module != p || len(f.Calls) != len(f.CallPlans) || slices.ContainsFunc(f.CallPlans, HostCallPlan.local) {
			return nil, fmt.Errorf("ixgo2: %s requires process-local operations", f.Name)
		}
		// Allocate once for the functions discovered so far. A closed
		// image may discover another batch while remapping its calls.
		if len(code) == 0 {
			var n, hosts, lits int
			for _, next := range x.order[j:] {
				n += len(next.Code)
				hosts += len(next.CallPlans)
				lits += len(next.Literals)
			}
			code = make([]bytecode.Instruction, n)
			calls = make([]HostCall, hosts)
			literals = make([]ImageLiteral, lits)
		}
		img.Functions = append(img.Functions, FunctionImage{})
		out := &img.Functions[j]
		out.Code = takeWindow(&code, len(f.Code))
		if f.CallPlans != nil {
			out.Calls = takeWindow(&calls, len(f.CallPlans))
		}
		if len(f.Literals) > 0 {
			out.Literals = takeWindow(&literals, len(f.Literals))
		}
		if err := out.save(f, bound); err != nil {
			return nil, err
		}
		if x.ids != nil {
			x.rewrite(out, f.Code)
		}
		if len(f.Refs) == 0 {
			continue
		}
		out.Refs = make([]DebugRef, len(f.Refs))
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
				debug = append(debug, f.Refs[i].Object)
			}
		}
	}
	if x.ids != nil {
		// A helper may survive without the recursive caller that made it
		// eligible for caching. Recheck only the retained subgraph.
		if len(x.order) < len(p.code.Funcs) && slices.ContainsFunc(x.order, func(fn *Function) bool { return fn.Memo }) {
			for i := range img.Functions {
				img.Functions[i].Memo = false
			}
			selectMemo(x.order, func(id Reg) bool { return p.code.Funcs[id].Memo }, func(id Reg, _ memoPlan) {
				img.Functions[x.ids[id]].Memo = true
			})
		}
		kept := img.Names[:0]
		for _, entry := range img.Names {
			if newID, ok := x.ids[entry.Value]; ok {
				entry.Value = newID
				kept = append(kept, entry)
			}
		}
		img.Names = kept
	}
	if len(debug) > 0 {
		table, err := p.code.EncodeDebug(debug)
		if err != nil {
			return nil, err
		}
		img.DebugTypes = table
	}
	return &img, nil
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
		case *NativeQueryFunc:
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
	for _, c := range f.Captures {
		out.Captures = append(out.Captures, [2]Reg{c.Src, c.Dst})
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

// Number functions in discovery order, including forward and recursive edges.
// Instructions use zero-based IDs. Optional metadata reserves zero for nil.
type functionIndex struct {
	ids             map[Reg]Reg
	original, order []*Function
}

func (x *functionIndex) add(id Reg) Reg {
	if n, ok := x.ids[id]; ok {
		return n
	}
	n := Reg(len(x.order))
	x.ids[id] = n
	x.order = append(x.order, x.original[id])
	return n
}

func (x *functionIndex) optional(id *int) {
	if *id != 0 {
		*id = int(x.add(Reg(*id-1))) + 1
	}
}

func (x *functionIndex) methods(t *ImageDynamic) {
	if t == nil {
		return
	}
	for i := range t.Methods {
		x.optional(&t.Methods[i].Function)
	}
	for i, w := range t.Listed {
		t.Listed[i].Function = x.add(w.Function)
	}
}

func (p *Program) functionOrder(img *ProgramImage, names []string) (functionIndex, error) {
	if names == nil {
		return functionIndex{order: p.code.Funcs}, nil
	}
	x := functionIndex{ids: make(map[Reg]Reg), original: p.code.Funcs}
	for _, name := range names {
		id, ok := p.code.Names[p.code.Symbols.Key(name)]
		if !ok {
			return functionIndex{}, fmt.Errorf("ixgo2: unknown entry point %q", name)
		}
		x.add(id)
	}
	// Type metadata is visible through reflection or to the host. Keep all
	// of its targets even when no direct call refers to them.
	for i, id := range img.Init {
		img.Init[i] = x.add(id)
	}
	for _, e := range img.Exports {
		x.methods(e.Type)
		for i := range e.Sites {
			x.optional(&e.Sites[i].Function)
		}
	}
	if s := img.Symbols; s != nil {
		for _, d := range s.Receivers {
			x.methods(d)
		}
		for _, v := range s.Views {
			if a := v.Adapter; a != nil {
				x.optional(&a.Invoke)
				x.optional(&a.Factory)
				for i := range a.Methods {
					m := &a.Methods[i]
					x.optional(&m.Wrapper)
					x.optional(&m.Target)
				}
			}
		}
	}
	return x, nil
}

func (x *functionIndex) rewrite(f *FunctionImage, code []Instruction) {
	for i, in := range code {
		switch in.Op {
		case OpCall, OpGo, OpDefer, OpClosure:
			f.Code[i].A = x.add(in.A)
		}
	}
	for i := range f.Literals {
		l := &f.Literals[i]
		x.optional(&l.Closure)
		x.methods(l.Dynamic)
		if l.Method != nil {
			x.optional(&l.Method.Function)
		}
		if l.Reentry != nil {
			x.optional(&l.Reentry.Method)
		}
		if t := l.Factory; t != nil {
			for j, m := range t.Fields {
				t.Fields[j].Function = x.add(m.Function)
			}
		}
	}
}
