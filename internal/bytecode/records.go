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
	Address, Function, After bool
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
