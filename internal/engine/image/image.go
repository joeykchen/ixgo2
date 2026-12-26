// Package image reads, writes and inspects ixgo2 program images. Only the
// engine snapshots live functions and links the decoded records to a host.
package image

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"sync"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Program uses the engine's snapshot layout directly. The codec is generated
// here so the linker has no dependency on the file codec.
type Program engine.ProgramImage

func validateImageIndex(id engine.Reg, count int, label string) error {
	if int(id) >= count {
		return fmt.Errorf("ixgo2: invalid %s #%d", label, id)
	}
	return nil
}

// Decode reads into a zero Program without linking host bindings.
// Pass the decoder directly so reflection cannot retain the writer.
func Decode(data []byte, img *Program) (*token.FileSet, error) {
	return bytecode.Unmarshal(data, img, decodeProgram)
}

// Link copies the table records. The linked program can keep their
// slices and strings, but never a pointer into the table itself.
var loadScratch = sync.Pool{New: func() any { return new(Program) }}

// Bound each retained buffer. Very large, one-off images can be
// collected without a second pass over their records.
const maxCachedFunctions = 8192

func (img *Program) resetForLoad() bool {
	if cap(img.Functions) > maxCachedFunctions {
		return false
	}
	clear(img.Functions)
	*img = Program{Functions: img.Functions[:0]}
	return true
}

// Load links a trusted image with the current host bindings.
func Load(data []byte, opt engine.LoadOptions, bindings engine.Bindings) (*engine.Program, error) {
	img := loadScratch.Get().(*Program)
	defer func() {
		if img.resetForLoad() {
			loadScratch.Put(img)
		}
	}()
	fs, err := Decode(data, img)
	if err != nil {
		return nil, err
	}
	return (*engine.ProgramImage)(img).Link(fs, [bytecode.HeaderSize]byte(data), opt, bindings)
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
	collector := importCollector{names: map[string]bool{}}
	for _, e := range img.Exports {
		collector.methods(e.Type)
	}
	if img.Symbols != nil {
		for _, d := range img.Symbols.Receivers {
			collector.methods(d)
		}
	}
	for i := range img.Functions {
		if err := collector.function(i, &img.Functions[i], len(img.Functions)); err != nil {
			return nil, err
		}
	}
	return slices.Sorted(maps.Keys(collector.names)), nil
}

type importCollector struct{ names map[string]bool }

func (c importCollector) add(o engine.HostOrigin) {
	if o.External {
		c.names[o.Name] = true
	}
}

func (c importCollector) methods(t *engine.ImageDynamic) {
	if t == nil {
		return
	}
	for _, m := range t.Methods {
		if m.Adapter != nil {
			c.names[m.Adapter.Name] = true
		}
	}
}

func (c importCollector) function(index int, f *engine.FunctionImage, count int) error {
	if len(f.Locations) != len(f.Code) {
		return fmt.Errorf("function #%d: instruction and source location counts differ", index)
	}
	if err := c.instructions(index, f, count); err != nil {
		return err
	}
	for i := range f.Literals {
		if err := c.literal(&f.Literals[i]); err != nil {
			return err
		}
	}
	return nil
}

func (c importCollector) instructions(index int, f *engine.FunctionImage, count int) error {
	for pc, in := range f.Code {
		op, err := linkImageInstruction(in, fmt.Sprintf("function #%d pc %d", index, pc))
		if err != nil {
			return err
		}
		if engine.HasFunctionID(op.Op) {
			if err := validateImageIndex(op.A, count, fmt.Sprintf("function at #%d pc %d", index, pc)); err != nil {
				return err
			}
		}
		if op.Op == vm.Host {
			if err := validateImageIndex(op.A, len(f.Calls), fmt.Sprintf("host call at #%d pc %d", index, pc)); err != nil {
				return err
			}
		}
	}
	for _, call := range f.Calls {
		c.add(call.Origin)
	}
	return nil
}

func (c importCollector) literal(l *engine.ImageLiteral) error {
	if err := l.Validate(); err != nil {
		return err
	}
	switch {
	case l.Select != nil:
		return validateSelect(l.Select)
	case l.Address != nil:
		c.add(*l.Address)
	case l.Direct != nil:
		c.add(l.Direct.Origin)
	case l.Reentry != nil:
		c.names[l.Reentry.Origin.Name] = true
	case l.Factory != nil:
		c.names[l.Factory.Name] = true
	case l.Dynamic != nil:
		c.methods(l.Dynamic)
	case l.Adapter != nil:
		c.names[l.Adapter.Name] = true
	}
	return nil
}

func validateSelect(selectImage *bytecode.Select) error {
	for i, arm := range selectImage.Arms {
		if _, err := linkImageInstruction(arm.Code, fmt.Sprintf("select arm %d", i)); err != nil {
			return err
		}
	}
	return nil
}

func linkImageInstruction(in bytecode.Instruction, context string) (engine.Instruction, error) {
	op, err := engine.LinkInstruction(in)
	if err != nil {
		return engine.Instruction{}, fmt.Errorf("ixgo2: invalid %s: %w", context, err)
	}
	return op, nil
}
