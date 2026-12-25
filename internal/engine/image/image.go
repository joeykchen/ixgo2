// Package image reads, writes and inspects ixgo2 program images. Only the
// engine snapshots live functions and links the decoded records to a host.
package image

import (
	"fmt"
	"go/token"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Program uses the engine's snapshot layout directly. The codec is generated
// here so the linker has no dependency on the file codec.
type Program engine.ProgramImage

// Decode reads into a zero Program without linking host bindings.
// Pass the decoder directly so reflection cannot retain the writer.
func Decode(data []byte, img *Program) (*token.FileSet, error) {
	return bytecode.Unmarshal(data, img, decodeProgram)
}

// Load links a trusted image with the current host bindings.
func Load(data []byte, opt engine.LoadOptions, bindings engine.Bindings) (*engine.Program, error) {
	var img Program
	fs, err := Decode(data, &img)
	if err != nil {
		return nil, err
	}
	return (*engine.ProgramImage)(&img).Link(fs, [bytecode.HeaderSize]byte(data), opt, bindings)
}

// Imports decodes only the image records, without binding them to a host.
func Imports(data []byte) ([]string, error) {
	var img Program
	if _, err := Decode(data, &img); err != nil {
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
	for i := range img.Functions {
		f := &img.Functions[i]
		if len(f.Locations) != len(f.Code) {
			return nil, fmt.Errorf("function #%d: instruction and source location counts differ", i)
		}
		for pc, in := range f.Code {
			op, err := engine.LinkInstruction(in)
			if err != nil {
				return nil, err
			}
			if engine.HasFunctionID(op.Op) && int(op.A) >= len(img.Functions) {
				return nil, fmt.Errorf("function #%d pc %d: invalid function #%d", i, pc, op.A)
			}
			if op.Op == vm.Host && int(op.A) >= len(f.Calls) {
				return nil, fmt.Errorf("function #%d pc %d: invalid host call %d", i, pc, op.A)
			}
		}
		for _, c := range f.Calls {
			add(c.Origin)
		}
		for i := range f.Literals {
			l := &f.Literals[i]
			if err := l.Validate(); err != nil {
				return nil, err
			}
			switch {
			case l.Select != nil:
				for _, arm := range l.Select.Arms {
					if _, err := engine.LinkInstruction(arm.Code); err != nil {
						return nil, err
					}
				}
			case l.Address != nil:
				add(*l.Address)
			case l.Direct != nil:
				add(l.Direct.Origin)
			case l.Reentry != nil:
				names[l.Reentry.Origin.Name] = true
			case l.Factory != nil:
				names[l.Factory.Name] = true
			case l.Dynamic != nil:
				methods(l.Dynamic)
			case l.Adapter != nil:
				names[l.Adapter.Name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}
