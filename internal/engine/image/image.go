// Package image reads, writes and inspects ixgo2 program images. Only the
// engine snapshots live functions and links the decoded records to a host.
package image

import (
	"maps"
	"slices"

	"github.com/goplus/ixgo2/internal/bytecode"
	"github.com/goplus/ixgo2/internal/engine"
)

// Program uses the engine's snapshot layout directly. Transfer is generated
// here so the linker has no dependency on the file codec.
type Program engine.ProgramImage

// Marshal saves all functions unless entries select the roots of a closed program.
func Marshal(p *engine.Program, entries []string) ([]byte, error) {
	img, err := engine.Snapshot(p, entries)
	if err != nil {
		return nil, err
	}
	return Encode(engine.CodeOf(p).Files, (*Program)(img))
}

// Load links a trusted image with the current host bindings.
func Load(data []byte, opt engine.LoadOptions, bindings engine.Bindings) (*engine.Program, error) {
	var img Program
	fs, err := bytecode.Unmarshal(data, &img)
	if err != nil {
		return nil, err
	}
	return (*engine.ProgramImage)(&img).Link(fs, [bytecode.HeaderSize]byte(data), opt, bindings)
}

// Imports decodes only the image records, without binding them to a host.
func Imports(data []byte) ([]string, error) {
	var img Program
	if _, err := bytecode.Unmarshal(data, &img); err != nil {
		return nil, err
	}
	return img.Imports()
}

// Imports checks the stored opcodes and collects the external symbols
// without linking the image or requiring a host binding table.
func (img *Program) Imports() ([]string, error) {
	names := map[string]bool{}
	add := func(o engine.HostOrigin) {
		if o.External {
			names[o.Name] = true
		}
	}
	methods := func(t *engine.ImageDynamic) {
		if t != nil {
			for _, m := range t.Methods {
				if m.Adapter != nil {
					names[m.Adapter.Name] = true
				}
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
			if _, err := engine.LinkInstruction(in); err != nil {
				return nil, err
			}
		}
		for _, c := range f.Calls {
			add(c.Origin)
		}
		for _, l := range f.Literals {
			if l.Select != nil {
				for _, arm := range l.Select.Arms {
					if _, err := engine.LinkInstruction(arm.Code); err != nil {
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
			if l.Adapter != nil {
				names[l.Adapter.Name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}
