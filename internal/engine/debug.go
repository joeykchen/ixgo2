package engine

import (
	"sync"

	"github.com/goplus/ixgo2/internal/typetable"
)

func (d *DebugInfo) String() string { return d.Name() }

func DebugSnapshot(d *DebugInfo) any {
	v := d.snapshot
	if v.owner != nil {
		return v.owner.debugClosure(v.value.(*Closure))
	}
	return v.value
}

func DebugDeclaration(d *DebugInfo, decode func(typetable.Table, []DebugOperand)) any {
	if d == nil || d.snapshot == nil {
		return nil
	}
	r := d.snapshot
	if src := r.source; src != nil {
		src.once.Do(func() { decode(src.table, src.refs) })
	}
	return r.Object
}

type DebugOperand struct {
	ImageRef
	Object any
	source *debugTypes
}

type debugTypes struct {
	once  sync.Once
	table typetable.Table
	refs  []DebugOperand
}

func (img *ProgramImage) attachDebug(p *Program) {
	t := &debugTypes{table: img.DebugTypes, refs: make([]DebugOperand, len(img.DebugTypes.Roots))}
	start := 0
	for i := range img.Functions {
		refs := img.Functions[i].Refs
		end := start + len(refs)
		fn := p.code.Funcs[i]
		fn.Refs, fn.debugStart = t.refs[start:end:end], start
		for j, r := range refs {
			fn.Refs[j] = DebugOperand{ImageRef: r, source: t}
		}
		start = end
	}
}
