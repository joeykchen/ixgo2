package image

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/host"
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
	if p != nil {
		if err := engine.CodeOf(p).Classes.Validate(); err != nil {
			return nil, err
		}
	}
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

func writeProgram(w *bytecode.Writer, img *Program) {
	if ids := img.FunctionIDs; ids != nil {
		w.RemapA = func(op, a uint16) uint16 {
			if engine.HasFunctionID(engine.Opcode(op)) {
				return ids[a]
			}
			return a
		}
	}
	encodeProgram(w, img)
}

func (x *functionIndex) collect(p *engine.Program, entries []string) (*Program, error) {
	img, err := engine.Snapshot(p, entries != nil)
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
		first := len(img.Functions)
		if err := img.Append(x.order[start:]); err != nil {
			return nil, err
		}
		batch := img.Functions[first:]
		if x.ids != nil {
			for i := range batch {
				if err := x.rewrite(start+i, &batch[i]); err != nil {
					return nil, err
				}
			}
		}
		start += len(batch)
		if x.report != nil {
			// Parent IDs follow x.order. Only publication needs prior batches.
			img.Functions = img.Functions[:0]
		}
	}
	// Reports stop after discovery. Memo eligibility and sorted lookup
	// tables affect the image only, never the retained set.
	if x.report != nil {
		return nil, nil
	}
	img.RestrictMemo(x.order, x.ids)
	img.Names = retainedFunctionNames(code.Names, x.ids)
	// All callbacks in a fresh compilation originate in function parameters.
	// Older loaded images may still include signatures from discarded code.
	if x.ids == nil || len(x.order) == len(code.Funcs) && code.ImageHeader == [bytecode.HeaderSize]byte{} {
		img.CallbackIDs = bytecode.Entries(code.CallbackIDs)
	} else {
		img.CallbackIDs = retainedCallbacks(code.CallbackIDs, img.Functions)
	}
	img.FunctionIDs = x.ids
	return (*Program)(&img.ProgramImage), nil
}

// Only callback parameters authorize BindCallback. Slot zero identifies the
// function itself when used as a value. Type IDs are shared with reflection.
func retainedCallbacks(ids map[string]int, funcs []engine.FunctionImage) []bytecode.Entry[int] {
	if len(ids) == 0 {
		return nil
	}
	used := make(map[int]bool)
	for i := range funcs {
		for j, id := range funcs[i].Signatures {
			if j != 0 && id != 0 {
				used[id] = true
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	kept := make(map[string]int, min(len(used), len(ids)))
	for key, id := range ids {
		if !used[id] {
			continue
		}
		kept[key] = id
		// Wrappers resolve nested inputs and factory results by signature.
		for nested := range host.NestedCallbacks(key) {
			if child := ids[nested]; child != 0 {
				kept[nested] = child
			}
		}
	}
	return bytecode.Entries(kept)
}

// Only sort retained names, including all aliases for each reachable function.
func retainedFunctionNames(names map[string]engine.Reg, ids map[engine.Reg]engine.Reg) []bytecode.Entry[engine.Reg] {
	if ids == nil || len(names) == 0 {
		return bytecode.Entries(names)
	}
	kept := make([]bytecode.Entry[engine.Reg], 0, min(len(names), len(ids)))
	for name, id := range names {
		if i, ok := ids[id]; ok {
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

func (x *functionIndex) add(id engine.Reg, reason string) (engine.Reg, error) {
	if n, ok := x.ids[id]; ok {
		return n, nil
	}
	if int(id) >= len(x.original) {
		return 0, fmt.Errorf("ixgo2: invalid function #%d", id)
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
	return n, nil
}

func (x *functionIndex) optional(id *int, reason string) error {
	if *id < 0 {
		return fmt.Errorf("ixgo2: invalid optional function #%d", *id)
	}
	if *id != 0 {
		mapped, err := x.add(engine.Reg(*id-1), reason)
		if err != nil {
			return err
		}
		*id = int(mapped) + 1
	}
	return nil
}

func (x *functionIndex) optionalRange(n int, ref func(int) *int, reason string) error {
	for i := 0; i < n; i++ {
		if err := x.optional(ref(i), reason); err != nil {
			return err
		}
	}
	return nil
}

func (x *functionIndex) addRange(n int, get func(int) engine.Reg, set func(int, engine.Reg), reason string) error {
	for i := 0; i < n; i++ {
		mapped, err := x.add(get(i), reason)
		if err != nil {
			return err
		}
		set(i, mapped)
	}
	return nil
}

func (x *functionIndex) methods(t *engine.ImageDynamic, method, listed string) error {
	if t == nil {
		return nil
	}
	if err := x.optionalRange(len(t.Methods), func(i int) *int { return &t.Methods[i].Function }, method); err != nil {
		return err
	}
	if err := x.addRange(len(t.Listed), func(i int) engine.Reg { return t.Listed[i].Function }, func(i int, id engine.Reg) {
		t.Listed[i].Function = id
	}, listed); err != nil {
		return err
	}
	return nil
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
		if _, err := x.add(id, "entry"); err != nil {
			return err
		}
	}
	// Type metadata is visible through reflection or to the host. Keep all
	// of its targets even when no direct call refers to them.
	if err := x.addRange(len(img.Init), func(i int) engine.Reg { return img.Init[i] }, func(i int, id engine.Reg) {
		img.Init[i] = id
	}, "init"); err != nil {
		return err
	}
	for class := range img.Classes.All() {
		if err := x.optional(&class.Entry, "class.entry"); err != nil {
			return err
		}
		if err := x.optional(&class.Attach, "class.attach"); err != nil {
			return err
		}
		for i := range class.Fields {
			field := &class.Fields[i]
			if err := x.optional(&field.Address, "class.address"); err != nil {
				return err
			}
			if err := x.optional(&field.Copy, "class.clone"); err != nil {
				return err
			}
		}
	}
	for _, e := range img.Exports {
		if err := x.methods(e.Type, "export.method", "export.listed"); err != nil {
			return err
		}
		if err := x.optionalRange(len(e.Sites), func(i int) *int { return &e.Sites[i].Function }, "export.site"); err != nil {
			return err
		}
	}
	s := img.Symbols
	if s == nil {
		return nil
	}
	for _, d := range s.Receivers {
		if err := x.methods(d, "receiver.method", "receiver.listed"); err != nil {
			return err
		}
	}
	for _, v := range s.Views {
		a := v.Adapter
		if a == nil {
			continue
		}
		if sig := a.Signature; sig != nil {
			if err := x.optional(&sig.Invoke, "reflect.invoke"); err != nil {
				return err
			}
			if err := x.optional(&sig.Factory, "reflect.factory"); err != nil {
				return err
			}
		}
		if err := x.optionalRange(len(a.Methods), func(i int) *int { return &a.Methods[i].Wrapper }, "reflect.wrapper"); err != nil {
			return err
		}
		if err := x.optionalRange(len(a.Methods), func(i int) *int { return &a.Methods[i].Target }, "reflect.target"); err != nil {
			return err
		}
	}
	return nil
}

func (x *functionIndex) rewrite(id int, f *engine.FunctionImage) error {
	x.parent = id
	// Discover edges without editing borrowed code. The encoder maps IDs
	// in the outgoing instruction words once all targets have been visited.
	for _, in := range f.Code {
		if engine.HasFunctionID(in.Op) {
			if _, err := x.add(in.A, x.instructionReason(in.Op)); err != nil {
				return err
			}
		}
	}
	for i := range f.Literals {
		l := &f.Literals[i]
		switch {
		case l.Closure != 0:
			if err := x.optional(&l.Closure, "literal.closure"); err != nil {
				return err
			}
		case l.Dynamic != nil:
			if err := x.methods(l.Dynamic, "literal.dynamic", "literal.listed"); err != nil {
				return err
			}
		case l.Method != nil:
			if err := x.optional(&l.Method.Function, "literal.method"); err != nil {
				return err
			}
		case l.Reentry != nil:
			if err := x.optional(&l.Reentry.Method, "literal.reentry"); err != nil {
				return err
			}
		case l.Factory != nil:
			if err := x.addRange(len(l.Factory.Fields), func(i int) engine.Reg { return l.Factory.Fields[i].Function }, func(i int, id engine.Reg) {
				l.Factory.Fields[i].Function = id
			}, "literal.factory"); err != nil {
				return err
			}
		}
	}
	return nil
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
