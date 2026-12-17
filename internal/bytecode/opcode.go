package bytecode

// WireOpcode identifies an operation in an .ixb image. The linker owns the
// correspondence with the executable instruction set.
type WireOpcode uint16

// Instruction is the on-disk record. Function bodies pack four little-endian
// words. Select arms use the same fields with the normal presence mask.
type Instruction struct {
	Op      WireOpcode
	D, A, B uint16
}
