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
	return LoadWithImports(data, opt, bindings, nil)
}

// LoadWithImports reports the external requirements of the same image we link.
// It never retains visit or exposes borrowed records from the scratch pool.
func LoadWithImports(data []byte, opt engine.LoadOptions, bindings engine.Bindings, visit func(engine.HostOrigin, string)) (*engine.Program, error) {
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
	if visit != nil {
		if err := img.scan(importCollector{visit: visit}); err != nil {
			return nil, err
		}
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
	if err := img.scan(collector); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(collector.names)), nil
}

func (img *Program) scan(collector importCollector) error {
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
			return err
		}
	}
	return nil
}

type importCollector struct {
	names map[string]bool
	visit func(engine.HostOrigin, string)
}

func (c importCollector) add(o engine.HostOrigin, kind string) {
	if c.visit != nil {
		c.visit(o, kind)
	} else {
		c.names[o.Name] = true
	}
}

func (c importCollector) method(name string, layout any) {
	o := engine.HostOrigin{Name: name}
	if c.visit != nil {
		o.Signature = fmt.Sprintf("%v", layout)
	}
	c.add(o, "method")
}

func (c importCollector) methods(t *engine.ImageDynamic) {
	if t == nil {
		return
	}
	for _, m := range t.Methods {
		if m.Adapter != nil {
			c.method(m.Adapter.Name, *m.Adapter)
		}
	}
}

func (c importCollector) function(index int, f *engine.FunctionImage, count int) error {
	if len(f.Locations) != len(f.Code) {
		return fmt.Errorf("function #%d: instruction and source location counts differ", index)
	}
	for pc, in := range f.Code {
		op, err := engine.LinkInstruction(in)
		if err != nil {
			return fmt.Errorf("ixgo2: invalid function #%d pc %d: %w", index, pc, err)
		}
		if engine.HasFunctionID(op.Op) && int(op.A) >= count {
			return fmt.Errorf("ixgo2: invalid function at #%d pc %d #%d", index, pc, op.A)
		}
		if op.Op == vm.Host && int(op.A) >= len(f.Calls) {
			return fmt.Errorf("ixgo2: invalid host call at #%d pc %d #%d", index, pc, op.A)
		}
	}
	for _, call := range f.Calls {
		if call.Origin.External {
			c.add(call.Origin, "call")
		}
	}
	for i := range f.Literals {
		if err := c.literal(&f.Literals[i]); err != nil {
			return err
		}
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
		if l.Address.External {
			c.add(*l.Address, "variable")
		}
	case l.Direct != nil:
		o := l.Direct.Origin
		if o.External {
			if c.visit != nil {
				o.Signature = fmt.Sprintf("%v -> %v", l.Direct.Params, l.Direct.Result)
			}
			c.add(o, "direct")
		}
	case l.Reentry != nil:
		c.add(l.Reentry.Origin, "callback")
	case l.Factory != nil:
		o := engine.HostOrigin{Name: l.Factory.Name}
		if c.visit != nil {
			o.Signature = l.Factory.Table
			for _, f := range l.Factory.Fields {
				o.Signature += fmt.Sprintf(" %q %q %q %q", f.Name, f.Tag, f.Type, f.Signature)
			}
		}
		c.add(o, "factory")
	case l.Dynamic != nil:
		c.methods(l.Dynamic)
	case l.Adapter != nil:
		c.method(l.Adapter.Name, *l.Adapter)
	}
	return nil
}

func validateSelect(selectImage *bytecode.Select) error {
	for i, arm := range selectImage.Arms {
		if _, err := engine.LinkInstruction(arm.Code); err != nil {
			return fmt.Errorf("ixgo2: invalid select arm %d: %w", i, err)
		}
	}
	return nil
}
