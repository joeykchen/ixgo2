package bytecode

import (
	"encoding/binary"
	"go/token"
	"slices"
	"unsafe"
)

type Writer struct {
	budget
	data       []byte
	signatures map[*DebugSignature]uint64
}

func newWriter() *Writer {
	return &Writer{budget: budget{nodesLeft: maxNodes, bytesLeft: maxDecodedBytes}}
}

func (c *Writer) grow(n int) {
	if n < 0 || n > maxImageBytes-len(c.data) {
		panic(errLimit)
	}
	need := len(c.data) + n
	if need <= cap(c.data) {
		return
	}
	capacity := max(512, cap(c.data)*2)
	capacity = min(maxImageBytes, max(capacity, need))
	data := make([]byte, len(c.data), capacity)
	copy(data, c.data)
	c.data = data
}

func (c *Writer) growData(n int) {
	if n < 0 || n > maxImageBytes-len(c.data) {
		panic(errLimit)
	}
	c.grow(n)
}

func (c *Writer) number(n uint64) {
	c.grow(binary.MaxVarintLen64)
	c.data = binary.AppendUvarint(c.data, n)
}

// Presence packs the stored fields in declaration order.
func Presence(fields ...bool) uint64 {
	var mask uint64
	for i, ok := range fields {
		if ok {
			mask |= 1 << i
		}
	}
	return mask
}

func (c *Writer) Record(mask uint64) uint64 {
	c.Begin()
	c.number(mask)
	return mask
}

func WriteSigned[T signed](c *Writer, x *T) {
	c.visit()
	c.grow(binary.MaxVarintLen64)
	c.data = binary.AppendVarint(c.data, int64(*x))
}

func WriteUnsigned[T unsigned](c *Writer, x *T) { c.visit(); c.number(uint64(*x)) }

// The first occurrence defines a signature. Later uses cost one ordinal
// and pruning naturally renumbers only the definitions that survive.
func (c *Writer) signature(x **DebugSignature) {
	c.visit()
	if id, ok := c.signatures[*x]; ok {
		c.number(id)
		return
	}
	if c.signatures == nil {
		c.signatures = make(map[*DebugSignature]uint64)
	}
	id := uint64(len(c.signatures))
	c.signatures[*x] = id
	c.number(id)
	c.reserve(1, unsafe.Sizeof(*x))
	WriteTarget(c, x)
	EncodeDebugSignature(c, *x)
	c.End()
}

func (c *Writer) flag(ok bool) {
	if ok {
		c.number(1)
	} else {
		c.number(0)
	}
}

func WriteBool(c *Writer, x *bool) { c.visit(); c.flag(*x) }

func WriteText[T ~string](c *Writer, x *T) {
	c.visit()
	c.number(uint64(len(*x)))
	c.reserve(len(*x), 1)
	if len(*x) > maxImageBytes-len(c.data) {
		panic(errLimit)
	}
	c.grow(len(*x))
	c.data = append(c.data, (*x)...)
}

func WritePointer[T any](c *Writer, x **T) bool {
	c.flag(*x != nil)
	if *x == nil {
		c.Begin()
		return false
	}
	WriteTarget(c, x)
	return true
}

func WriteTarget[T any](c *Writer, x **T) {
	c.Begin()
	c.reserve(1, unsafe.Sizeof(**x))
}

func writeCount[S ~[]E, E any](c *Writer, x *S, limit int) int {
	if *x == nil {
		c.number(0)
		return 0
	}
	n := len(*x)
	c.number(uint64(n) + 1)
	if n > limit || n > maxImageBytes-len(c.data) {
		panic(errLimit)
	}
	c.reserve(n, unsafe.Sizeof((*x)[0]))
	return n
}

func WriteSlice[S ~[]E, E any](c *Writer, x *S) int { c.Begin(); return writeCount(c, x, c.nodesLeft) }

func WriteIndexed[E any](c *Writer, x *Table[E]) int {
	c.Begin()
	return writeCount(c, x, min(maxEntries, c.nodesLeft))
}

func (c *Writer) Instructions(x *[]Instruction) {
	c.visit()
	n := writeCount(c, x, min(maxEntries, c.nodesLeft))
	c.nodesLeft -= n
	if n > (maxImageBytes-len(c.data))/8 {
		panic(errLimit)
	}
	c.data = slices.Grow(c.data, 8*n)
	for _, in := range *x {
		word := uint64(in.Op) | uint64(in.D)<<16 | uint64(in.A)<<32 | uint64(in.B)<<48
		c.data = binary.LittleEndian.AppendUint64(c.data, word)
	}
}

func (c *Writer) Positions(x *[]token.Pos) {
	c.visit()
	n := writeCount(c, x, min(maxEntries, c.nodesLeft))
	c.nodesLeft -= n
	var last token.Pos
	c.grow(n)
	for _, pos := range *x {
		if pos < 0 {
			panic(errData)
		}
		c.data = binary.AppendVarint(c.data, int64(pos-last))
		last = pos
	}
	if len(c.data) > maxImageBytes {
		panic(errLimit)
	}
}

func (c *Writer) Blob(x *[]byte) {
	c.visit()
	writeCount(c, x, maxImageBytes)
	c.grow(len(*x))
	c.data = append(c.data, (*x)...)
}
