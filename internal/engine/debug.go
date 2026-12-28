package engine

import (
	"go/token"
	"sort"
	"sync"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// DebugInfo identifies the instruction and enclosing function declaration.
// PC is a virtual program counter.
type DebugInfo struct {
	Position    token.Position
	Declaration token.Position
	Function    string
	PC          uintptr
	// IsAddr reports an address expression. Its value is a detached snapshot.
	IsAddr   bool
	Expr     any
	pos      token.Pos
	snapshot *debugValue
}

func (d *DebugInfo) String() string { return d.Name() }

func DebugSnapshot(d *DebugInfo) any {
	v := d.snapshot
	if v.owner != nil {
		return v.owner.debugClosure(v.value.(*Closure))
	}
	return v.value
}

type DebugRef = bytecode.DebugRef[Kind]

// The cache is separate from the program. Keeping a scalar event must
// not retain the executing instance or the rest of its bytecode.
type debugDeclarations struct {
	mu      sync.Mutex
	objects map[debugKey]any
}

// Distinct instantiations can share a source position. The compiler and
// image reader preserve a single signature pointer per declaration.
type debugKey struct {
	name      string
	pos       token.Pos
	signature *bytecode.DebugSignature
	basic     uint8
	function  bool
}

// DebugDeclaration materializes only the requested declaration. A nil
// decoder checks the cache without constructing a Go object.
func DebugDeclaration(d *DebugInfo, decode func(DebugRef) any) any {
	if d == nil || d.snapshot == nil || d.snapshot.Name == "" {
		return nil
	}
	cache, r := d.snapshot.declarations, d.snapshot.DebugRef
	key := debugKey{r.Name, r.Decl, r.Signature, r.Basic, r.Function}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if obj := cache.objects[key]; obj != nil || decode == nil {
		return obj
	}
	if cache.objects == nil {
		cache.objects = make(map[debugKey]any)
	}
	obj := decode(*r)
	cache.objects[key] = obj
	return obj
}

// Debug hooks and Stack share one snapshot. Do not retain a VM register
// or an instance for a scalar value. Only a closure needs its owner.
type debugValue struct {
	*DebugRef
	declarations *debugDeclarations
	value        any
	owner        *Instance
}

func (fr *Frame) debugOperand() *DebugRef {
	refs := fr.Fn.Refs
	j := sort.Search(len(refs), func(i int) bool { return int(refs[i].PC) >= fr.PC })
	if j == len(refs) || int(refs[j].PC) != fr.PC {
		return nil
	}
	return &refs[j]
}

func (f *Func) debugRead(fr *Frame, r *DebugRef) *debugValue {
	if r == nil {
		return nil
	}
	d := &debugValue{DebugRef: r, declarations: fr.Fn.Module.debug}
	if !d.isVariable() {
		return d
	}
	// Word code can zero a local of any type, but only assign numbers or booleans.
	var raw Slot
	if f.state.Words == nil {
		raw = f.state.Regs[fr.Base+int(r.Src)]
	} else if k := r.Kind.StorageKind(); k.wordKind() {
		raw = unpackWord(f.state.Words[fr.Base+int(r.Src)], k)
	}
	if r.Address {
		cell := stableCell(raw)
		if cell == nil {
			return nil
		}
		raw = storage.Read(*cell)
	}
	if r.Kind == Callable {
		if cl, ok := raw.X.(*Closure); ok && cl != nil {
			d.owner, d.value = f.state.Instance, cl
		}
	} else if r.Address {
		if !r.Kind.IsScalar() {
			return nil
		}
		// A one-element backing array owns the snapshot. It has the native
		// scalar type, but no link back to the live script cell.
		layout := r.Kind.ArrayOps()
		data := layout.zero(1)
		layout.Slice.Sequence().assign(data, 0, raw)
		d.value = layout.Own(data).At(0)
	} else {
		d.value = Value{raw, r.Kind}.Interface()
	}
	return d
}

func (i *Instance) debugClosure(cl *Closure) any {
	t, err := cl.Fn.goSignature()
	if err != nil {
		return nil
	}
	return cl.Fn.reflectFunc(t, func(args []Value) Value { return i.callClosure(cl, args) })
}

func (r *debugValue) isVariable() bool { return !r.Function && r.Name != "" }

// Name returns the source object's unqualified name.
func (d *DebugInfo) Name() string {
	if d == nil || d.snapshot == nil {
		return ""
	}
	return d.snapshot.Name
}

// Register returns the frame-local register holding the observed value.
// Slots may be reused after the instruction. Missing operands and direct
// functions have no source register and return -1.
func (d *DebugInfo) Register() int {
	if d != nil && d.snapshot != nil && d.snapshot.isVariable() {
		return int(d.snapshot.Src)
	}
	return -1
}

// Pos reports the source operand's position, falling back to the instruction.
func (d *DebugInfo) Pos() token.Pos {
	if d == nil {
		return token.NoPos
	}
	if d.snapshot != nil {
		return d.snapshot.Pos
	}
	return d.pos
}

// FunctionName returns the enclosing script function.
func (d *DebugInfo) FunctionName() string {
	if d == nil {
		return ""
	}
	return d.Function
}

// FunctionName returns the script function containing the failed operation.
func (p *PanicInfo) FunctionName() string {
	if p == nil {
		return ""
	}
	return p.Function
}
