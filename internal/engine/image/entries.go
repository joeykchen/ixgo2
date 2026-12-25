package image

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

// Marshal saves every function unless entries select the roots of a closed program.
func Marshal(p *engine.Program, entries []string) ([]byte, error) {
	img, err := engine.Snapshot(p)
	if err != nil {
		return nil, err
	}
	code := engine.CodeOf(p)
	x := functionIndex{original: code.Funcs}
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
			for i, f := range batch {
				x.rewrite(&img.Functions[start+i], f.Code)
			}
		}
		start += len(batch)
	}
	if err := img.Finish(x.order, x.ids); err != nil {
		return nil, err
	}
	img.Names = x.names(code.Names)
	view := (*Program)(&img.ProgramImage)
	if entries == nil && code.ImageHeader != [bytecode.HeaderSize]byte{} {
		// Unmodified loaded images preserve the original v2 file table.
		return Encode(code.Files, view)
	}
	return encodeSnapshot(code.Files, view)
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
}

func (x *functionIndex) add(id engine.Reg) engine.Reg {
	if n, ok := x.ids[id]; ok {
		return n
	}
	n := engine.Reg(len(x.order))
	x.ids[id] = n
	x.order = append(x.order, x.original[id])
	return n
}

func (x *functionIndex) optional(id *int) {
	if *id != 0 {
		*id = int(x.add(engine.Reg(*id-1))) + 1
	}
}

func (x *functionIndex) methods(t *engine.ImageDynamic) {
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

func (x *functionIndex) roots(img *engine.ProgramImage, code *engine.Code, names []string) error {
	n := min(len(names), len(code.Funcs))
	x.ids = make(map[engine.Reg]engine.Reg, n)
	x.order = make([]*engine.Function, 0, n)
	for _, name := range names {
		id, ok := code.Names[code.Symbols.Key(name)]
		if !ok {
			return fmt.Errorf("ixgo2: unknown entry point %q", name)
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
				if sig := a.Signature; sig != nil {
					x.optional(&sig.Invoke)
					x.optional(&sig.Factory)
				}
				for i := range a.Methods {
					m := &a.Methods[i]
					x.optional(&m.Wrapper)
					x.optional(&m.Target)
				}
			}
		}
	}
	return nil
}

func (x *functionIndex) rewrite(f *engine.FunctionImage, code []engine.Instruction) {
	for i, in := range code {
		if engine.HasFunctionID(in.Op) {
			f.Code[i].A = x.add(in.A)
		}
	}
	for i := range f.Literals {
		l := &f.Literals[i]
		switch {
		case l.Closure != 0:
			x.optional(&l.Closure)
		case l.Dynamic != nil:
			x.methods(l.Dynamic)
		case l.Method != nil:
			x.optional(&l.Method.Function)
		case l.Reentry != nil:
			x.optional(&l.Reentry.Method)
		case l.Factory != nil:
			for j, m := range l.Factory.Fields {
				l.Factory.Fields[j].Function = x.add(m.Function)
			}
		}
	}
}
