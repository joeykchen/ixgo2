package engine

import (
	"fmt"
	"maps"
	"slices"

	"github.com/goplus/ixgo2/internal/bytecode"
)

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

func BytecodeImports(data []byte) ([]string, error) {
	var img ProgramImage
	if _, err := bytecode.Unmarshal(data, &img); err != nil {
		return nil, err
	}
	return img.Imports()
}

// Imports checks the stored opcodes and collects the external symbols
// without linking the image or requiring a host binding table.
func (img *ProgramImage) Imports() ([]string, error) {
	names := map[string]bool{}
	add := func(o HostOrigin) {
		if o.External {
			names[o.Name] = true
		}
	}
	adapter := func(m *methodLayout) {
		if m != nil {
			names[m.Name] = true
		}
	}
	methods := func(t *ImageDynamic) {
		if t != nil {
			for _, m := range t.Methods {
				adapter(m.Adapter)
			}
		}
	}
	for _, e := range img.Exports {
		methods(e.Type)
	}
	if img.Symbols != nil {
		for _, d := range img.Symbols.Receivers {
			methods(d)
		}
	}
	for _, f := range img.Functions {
		for _, in := range f.Code {
			if _, err := linkInstruction(in); err != nil {
				return nil, err
			}
		}
		for _, c := range f.Calls {
			add(c.Origin)
		}
		for _, l := range f.Literals {
			if l.Select != nil {
				for _, arm := range l.Select.Arms {
					if _, err := linkInstruction(arm.Code); err != nil {
						return nil, err
					}
				}
			}
			if l.Address != nil {
				add(*l.Address)
			}
			if l.Direct != nil {
				add(l.Direct.Origin)
			}
			if l.Reentry != nil {
				names[l.Reentry.Origin.Name] = true
			}
			if l.Factory != nil {
				names[l.Factory.Name] = true
			}
			methods(l.Dynamic)
			adapter(l.Adapter)
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}
