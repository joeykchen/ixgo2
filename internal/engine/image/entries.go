package image

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

// EntryRetention records the first edge that kept a function in a closed image.
type EntryRetention struct {
	Name, Reason       string
	OriginalID, Parent int
	Instructions       int
	MethodWrap         bool
}

// ExplainEntryPoints follows the same discovery order as Marshal, without encoding.
func ExplainEntryPoints(p *engine.Program, entries []string) ([]EntryRetention, error) {
	x := functionIndex{report: []EntryRetention{}, parent: -1}
	if _, err := x.collect(p, entries); err != nil {
		return nil, err
	}
	return x.report, nil
}

// Marshal saves every function unless entries select the roots of a closed program.
func Marshal(p *engine.Program, entries []string) ([]byte, error) {
	var x functionIndex
	view, err := x.collect(p, entries)
	if err != nil {
		return nil, err
	}
	code := engine.CodeOf(p)
	if entries == nil && code.ImageHeader != [bytecode.HeaderSize]byte{} {
		// Unmodified loaded images preserve the original file table.
		return Encode(code.Files, view)
	}
	return encodeSnapshot(code.Files, view)
}

func (x *functionIndex) collect(p *engine.Program, entries []string) (*Program, error) {
	img, err := engine.Snapshot(p)
	if err != nil {
		return nil, err
	}
	code := engine.CodeOf(p)
	x.original = code.Funcs
	if entries == nil {
		x.order = code.Funcs
	} else if err := x.roots(&img.ProgramImage, code, entries); err != nil {
		return nil, err
	}
	// Rewriting references can enqueue another batch. Unreachable functions
	// may contain process-local operations and must never be snapshotted.
	img.Functions = make([]engine.FunctionImage, 0, len(x.order))
	for start := 0; start < len(x.order); {
		batch := x.order[start:]
		if err := img.Append(batch); err != nil {
			return nil, err
		}
		if x.ids != nil {
			for id := start; id < len(img.Functions); id++ {
				x.rewrite(id, &img.Functions[id])
			}
		}
		start = len(img.Functions)
	}
	// Reports stop after discovery. Memo eligibility and sorted aliases
	// affect the image only, never the retained set.
	if x.report != nil {
		return nil, nil
	}
	img.RestrictMemo(x.order, x.ids)
	img.Names = x.names(code.Names)
	return (*Program)(&img.ProgramImage), nil
}

// Only sort retained names, including all aliases for each reachable function.
func (x *functionIndex) names(names map[string]engine.Reg) []bytecode.Entry[engine.Reg] {
	if x.ids == nil || len(names) == 0 {
		return bytecode.Entries(names)
	}
	kept := make([]bytecode.Entry[engine.Reg], 0, min(len(names), len(x.ids)))
	for name, id := range names {
		if i, ok := x.ids[id]; ok {
			kept = append(kept, bytecode.Entry[engine.Reg]{Key: name, Value: i})
		}
	}
	bytecode.SortEntries(kept)
	return kept
}

// Number functions in discovery order, including forward and recursive edges.
// Instructions use zero-based IDs. Optional metadata reserves zero for nil.
type functionIndex struct {
	ids             map[engine.Reg]engine.Reg
	original, order []*engine.Function
	report          []EntryRetention
	parent          int
}

func (x *functionIndex) add(id engine.Reg, reason string) engine.Reg {
	if n, ok := x.ids[id]; ok {
		return n
	}
	n := engine.Reg(len(x.order))
	x.ids[id] = n
	f := x.original[id]
	x.order = append(x.order, f)
	if x.report != nil {
		x.report = append(x.report, EntryRetention{
			Name: f.Qualified, OriginalID: int(id), Parent: x.parent, Reason: reason,
			MethodWrap: f.MethodWrap, Instructions: len(f.Code),
		})
	}
	return n
}

func (x *functionIndex) optional(id *int, reason string) {
	if *id != 0 {
		*id = int(x.add(engine.Reg(*id-1), reason)) + 1
	}
}

func (x *functionIndex) methods(t *engine.ImageDynamic, method, listed string) {
	if t == nil {
		return
	}
	for i := range t.Methods {
		x.optional(&t.Methods[i].Function, method)
	}
	for i, w := range t.Listed {
		t.Listed[i].Function = x.add(w.Function, listed)
	}
}

func (x *functionIndex) roots(img *engine.ProgramImage, code *engine.Code, names []string) error {
	n := min(len(names), len(code.Funcs))
	x.ids = make(map[engine.Reg]engine.Reg, n)
	x.order = make([]*engine.Function, 0, n)
	for _, name := range names {
		id, ok := code.Names[code.Symbols.Key(name)]
		if !ok {
			return fmt.Errorf("ixgo2: unknown entry point %q", name)
		}
		x.add(id, "entry")
	}
	// Type metadata is visible through reflection or to the host. Keep all
	// of its targets even when no direct call refers to them.
	for i, id := range img.Init {
		img.Init[i] = x.add(id, "init")
	}
	for _, e := range img.Exports {
		x.methods(e.Type, "export.method", "export.listed")
		for i := range e.Sites {
			x.optional(&e.Sites[i].Function, "export.site")
		}
	}
	s := img.Symbols
	if s == nil {
		return nil
	}
	for _, d := range s.Receivers {
		x.methods(d, "receiver.method", "receiver.listed")
	}
	for _, v := range s.Views {
		a := v.Adapter
		if a == nil {
			continue
		}
		if sig := a.Signature; sig != nil {
			x.optional(&sig.Invoke, "reflect.invoke")
			x.optional(&sig.Factory, "reflect.factory")
		}
		for i := range a.Methods {
			m := &a.Methods[i]
			x.optional(&m.Wrapper, "reflect.wrapper")
			x.optional(&m.Target, "reflect.target")
		}
	}
	return nil
}

func (x *functionIndex) rewrite(id int, f *engine.FunctionImage) {
	x.parent = id
	for i, in := range x.order[id].Code {
		if engine.HasFunctionID(in.Op) {
			f.Code[i].A = x.add(in.A, x.instructionReason(in.Op))
		}
	}
	for i := range f.Literals {
		l := &f.Literals[i]
		switch {
		case l.Closure != 0:
			x.optional(&l.Closure, "literal.closure")
		case l.Dynamic != nil:
			x.methods(l.Dynamic, "literal.dynamic", "literal.listed")
		case l.Method != nil:
			x.optional(&l.Method.Function, "literal.method")
		case l.Reentry != nil:
			x.optional(&l.Reentry.Method, "literal.reentry")
		case l.Factory != nil:
			for j, m := range l.Factory.Fields {
				l.Factory.Fields[j].Function = x.add(m.Function, "literal.factory")
			}
		}
	}
}

// HasFunctionID alone controls reachability. Classify edges only when
// collecting a report, with a fallback for future instruction kinds.
func (x *functionIndex) instructionReason(op engine.Opcode) string {
	if x.report == nil {
		return ""
	}
	switch op {
	case engine.OpCall:
		return "instruction.call"
	case engine.OpGo:
		return "instruction.go"
	case engine.OpDefer:
		return "instruction.defer"
	case engine.OpClosure:
		return "instruction.closure"
	}
	return "instruction"
}
