package bytecode

import "go/token"

// The compiler and linker share these records. The storage kind is a
// 32-bit wire code whose interpretation belongs to the engine.
type Variable[K ~uint32] struct {
	Name  string
	Index uint16
	Kind  K
}

type DebugRef[K ~uint32] struct {
	Name                     string
	Decl, Pos                token.Pos
	PC, Src                  uint16
	Kind                     K
	Basic                    uint8
	Signature                *DebugSignature
	Address, Function, After bool
}

// Debug declarations are closed over basic types and fixed signatures.
// The numeric codes follow go/types.BasicKind without importing go/types.
// Byte and rune keep their spelling in debugger output.
const (
	DebugUnsafePointer = 18
	DebugLastBasic     = 25
	DebugByte          = DebugLastBasic + 1
	DebugRune          = DebugByte + 1
	MaxDebugParams     = 128
)

type DebugSignature struct {
	Params, Results []DebugField
}

type DebugField struct {
	Pos   token.Pos
	Name  string
	Basic uint8
}

func validDebugBasic(b uint8) bool {
	return b != 0 && b != DebugUnsafePointer && b <= DebugRune
}

func (r *DebugRef[K]) ValidType() bool {
	s := r.Signature
	if s == nil {
		return !r.Function && validDebugBasic(r.Basic)
	}
	if r.Basic != 0 || len(s.Params)+len(s.Results) > MaxDebugParams {
		return false
	}
	for _, fields := range [][]DebugField{s.Params, s.Results} {
		for _, f := range fields {
			if !validDebugBasic(f.Basic) {
				return false
			}
		}
	}
	return true
}

// ValidDebugRefs checks the ordered, frame-relative operands for one function.
func ValidDebugRefs[K ~uint32](refs []DebugRef[K], instructions, size int) bool {
	for i := range refs {
		r := &refs[i]
		if int(r.PC) >= instructions || int(r.Src) >= size || r.Name == "" || !r.ValidType() || i > 0 && r.PC <= refs[i-1].PC {
			return false
		}
	}
	return true
}

type RecordEntry[K ~uint32] struct {
	Index, Width int
	Array        K
}

type PointerArg[K ~uint32] struct {
	Arg  int
	Elem K
}

type StreamArg struct {
	Arg    int
	Method string
}

// Host method lookup needs the wrapper and the declaration identity, but
// no runtime reflect.Type or live receiver. The wrapper owns the name.
type MethodWrapper struct {
	Function uint16
	Identity string
}

// WireOpcode identifies an operation in an .ixb image. The linker owns the
// correspondence with the executable instruction set.
type WireOpcode uint16

// Instruction is the on-disk record. Function bodies pack four little-endian
// words. Select arms use the same fields with the normal presence mask.
type Instruction struct {
	Op      WireOpcode
	D, A, B uint16
}

type Select struct {
	Arms     []SelectArm
	Fallback uint16
}

type SelectArm struct {
	Code   Instruction
	Target uint16
}
