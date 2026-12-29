// Package image reads, writes and inspects ixgo2 program images. Only the
// engine snapshots live functions and links the decoded records to a host.
package image

import (
	"errors"
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"sync"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Program uses the engine's snapshot layout directly. The codec is generated
// here so the linker has no dependency on the file codec.
type Program engine.ProgramImage

// Share only storage with the same lifetime within one function table.
type functionBlocks struct {
	remaining       int
	params, results bytecode.Block[engine.Kind]
	code            bytecode.Block[engine.Instruction]
	locations       bytecode.Block[token.Pos]
	literals        bytecode.Block[engine.ImageLiteral]
	refs            bytecode.Block[engine.DebugRef]
	signatures      bytecode.Block[int]
}

func decodeFunctions(c *bytecode.Reader, x *bytecode.Table[engine.FunctionImage]) {
	var blocks functionBlocks
	n := bytecode.ReadIndexed(c, x)
	for i := range n {
		blocks.remaining = n - i
		blocks.decodeFunctionImage(c, &(*x)[i])
	}
	c.End()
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
	p, _, err := LoadWithImports(data, opt, bindings, nil)
	return p, err
}

// CheckTarget checks an explicit script target against the linked image.
func CheckTarget(p *engine.Program, target string) error {
	if got := engine.CodeOf(p).Target; target != "" && got != target {
		// Passing target to fmt would allocate a computed GOOS/GOARCH even on success.
		return errors.New("ixgo2: script target " + strconv.Quote(got) + ", expected " + strconv.Quote(target))
	}
	return nil
}

// LoadWithImports reports the external requirements and returns the effective
// bindings, including scoped exits and overrides, used for this link.
// It never retains visit or exposes borrowed records from the scratch pool.
func LoadWithImports(data []byte, opt engine.LoadOptions, bindings engine.Bindings, visit func(engine.HostOrigin, string)) (*engine.Program, engine.Bindings, error) {
	img := loadScratch.Get().(*Program)
	defer func() {
		if img.resetForLoad() {
			loadScratch.Put(img)
		}
	}()
	fs, err := Decode(data, img)
	if err != nil {
		return nil, nil, err
	}
	bindings, scopes, err := engine.ScopedBindings(opt, bindings, func(digest string) bool {
		return slices.Contains(img.ScopeDigests, digest)
	})
	if err != nil {
		return nil, nil, err
	}
	if visit != nil {
		if err := img.scan(importCollector{add: visit, details: true}); err != nil {
			return nil, nil, err
		}
	}
	p, err := (*engine.ProgramImage)(img).Link(fs, [bytecode.HeaderSize]byte(data), opt, bindings, scopes)
	return p, bindings, err
}

// Requirements contains only dependencies of the selected image. Built-in
// queries do not appear in the external host ABI or its contract table.
type Requirements struct {
	Hosts            map[string]bool
	ScriptReflection bool
	ExactConstants   bool
}

// Inspect decodes the image once, without linking or running the program.
func Inspect(data []byte) (Requirements, error) {
	var img Program
	if _, err := Decode(data, &img); err != nil {
		return Requirements{}, err
	}
	return img.requirements()
}

func (img *Program) requirements() (Requirements, error) {
	req := Requirements{Hosts: make(map[string]bool)}
	if img.Symbols != nil && !img.Symbols.ReflectionOnly {
		for _, d := range img.Symbols.Declarations {
			if d.Symbol.Kind == token.CONST {
				req.ExactConstants = true
				break
			}
		}
	}
	c := importCollector{add: func(o engine.HostOrigin, _ string) { req.Hosts[o.Name] = true }, scriptReflection: &req.ScriptReflection}
	if err := img.scan(c); err != nil {
		return Requirements{}, err
	}
	return req, nil
}

func (r Requirements) Names() []string { return slices.Sorted(maps.Keys(r.Hosts)) }

// Imports checks the stored opcodes and collects the external symbols
// without linking the image or requiring a host binding table.
func (img *Program) Imports() ([]string, error) {
	req, err := img.requirements()
	return req.Names(), err
}

func (img *Program) scan(collector importCollector) error {
	for _, e := range img.Exports {
		if e.Adapter != "" {
			collector.external(engine.HostOrigin{Name: e.Adapter, External: true, Signature: e.Path + "." + e.Name}, "value")
		}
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
	add              func(engine.HostOrigin, string)
	details          bool // Name-only pruning does not need layout strings.
	scriptReflection *bool
}

func (c importCollector) layout(o engine.HostOrigin, kind string, layout interface{ LayoutSignature() string }) {
	if c.details {
		o.Signature = layout.LayoutSignature()
	}
	c.add(o, kind)
}

func (c importCollector) external(o engine.HostOrigin, kind string) {
	if o.External {
		c.add(o, kind)
	}
}

func (c importCollector) externalLayout(o engine.HostOrigin, kind string, layout interface{ LayoutSignature() string }) {
	if o.External {
		c.layout(o, kind, layout)
	}
}

func (c importCollector) methods(t *engine.ImageDynamic) {
	if t == nil {
		return
	}
	for _, m := range t.Methods {
		if m.Adapter != nil {
			c.layout(engine.HostOrigin{Name: m.Adapter.Name}, "method", m.Adapter)
		}
	}
}

func (c importCollector) function(index int, f *engine.FunctionImage, count int) error {
	if len(f.Locations) != len(f.Code) {
		return fmt.Errorf("function #%d: instruction and source location counts differ", index)
	}
	for pc, in := range f.Code {
		if err := validateInstruction(index, pc, in, len(f.Calls), count); err != nil {
			return err
		}
	}
	for _, call := range f.Calls {
		c.external(call.Origin, "call")
	}
	for i := range f.Literals {
		if err := c.literal(&f.Literals[i]); err != nil {
			return err
		}
	}
	return nil
}

func validateInstruction(index, pc int, in engine.Instruction, calls, functions int) error {
	if !engine.ValidImageOpcode(in.Op) {
		return fmt.Errorf("ixgo2: invalid function #%d pc %d: ixgo2: invalid bytecode opcode %d", index, pc, in.Op)
	}
	if engine.HasFunctionID(in.Op) && int(in.A) >= functions {
		return fmt.Errorf("ixgo2: invalid function at #%d pc %d #%d", index, pc, in.A)
	}
	if in.Op == vm.Host && int(in.A) >= calls {
		return fmt.Errorf("ixgo2: invalid host call at #%d pc %d #%d", index, pc, in.A)
	}
	return nil
}

func (c importCollector) literal(l *engine.ImageLiteral) error {
	if err := l.Validate(); err != nil {
		return err
	}
	switch {
	case l.Query != "" && c.scriptReflection != nil && !engine.CoreQuery(l.Query):
		*c.scriptReflection = true
	case l.Address != nil:
		c.external(*l.Address, "variable")
	case l.Direct != nil:
		c.externalLayout(l.Direct.Origin, "direct", l.Direct)
	case l.Reentry != nil:
		c.add(l.Reentry.Origin, "callback")
	case l.Factory != nil:
		c.layout(engine.HostOrigin{Name: l.Factory.Name}, "factory", l.Factory)
	case l.Dynamic != nil:
		c.methods(l.Dynamic)
	case l.Adapter != nil:
		c.layout(engine.HostOrigin{Name: l.Adapter.Name}, "method", l.Adapter)
	}
	return nil
}
